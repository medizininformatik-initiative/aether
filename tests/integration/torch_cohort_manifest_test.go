package integration

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

var manifestPatientIDs = []string{"pat-alpha-7f3", "pat-bravo-9c1"}

// torchJobExtension is the torch-job extension of a TORCH completion
// manifest. Like TORCH, it holds the patient IDs of the request.
const torchJobExtension = `{"url":"https://torch.mii.de/fhir/StructureDefinition/torch-job",` +
	`"valueObject":{"id":"job-1","parameters":{"paramBatch":["pat-alpha-7f3","pat-bravo-9c1"]}}}`

func cohortManifest(host string) string {
	return `{"requiresAccessToken":false,"output":[{"type":"Patient","url":"http://` + host + `/output/p.ndjson"}],` +
		`"extension":[` + torchJobExtension + `]}`
}

// manifestTORCH answers the status poll of job-1 with 200 and the manifest of
// manifest, and serves one NDJSON file. It counts the submits and the polls.
type manifestTORCH struct {
	server  *httptest.Server
	submits atomic.Int32
	polls   atomic.Int32
}

func newManifestTORCH(t *testing.T, manifest func(host string) string) *manifestTORCH {
	t.Helper()
	m := &manifestTORCH{}
	const ndjson = `{"resourceType":"Patient","id":"p1"}` + "\n"
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fhir/$extract-data":
			m.submits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		case "/fhir/__status/job-1":
			m.polls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(manifest(r.Host)))
		case "/output/p.ndjson":
			w.Header().Set("Content-Type", "application/fhir+ndjson")
			w.Header().Set("Content-Length", strconv.Itoa(len(ndjson)))
			_, _ = w.Write([]byte(ndjson))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *manifestTORCH) statusURL() string {
	return m.server.URL + "/fhir/__status/job-1"
}

func manifestTORCHConfig(baseURL string) models.TORCHConfig {
	return models.TORCHConfig{
		BaseURL:            baseURL,
		ExtractionTimeout:  5 * time.Second,
		PollingInterval:    10 * time.Millisecond,
		MaxPollingInterval: 10 * time.Millisecond,
	}
}

func newManifestClient(m *manifestTORCH, logs *bytes.Buffer) *services.TORCHClient {
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, logs)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}, models.TLSConfig{}, logger)
	return services.NewTORCHClient(manifestTORCHConfig(m.server.URL), httpClient, logger)
}

func assertNoManifestPatientID(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, id := range manifestPatientIDs {
			assert.NotContains(t, text, id)
		}
	}
}

func TestTORCHClient_PollOfCohortJobLogsNoPatientIDOfManifest(t *testing.T) {
	m := newManifestTORCH(t, cohortManifest)
	var logs bytes.Buffer
	client := newManifestClient(m, &logs)
	client.MarkCohortJob()

	fileURLsResult, err := client.PollExtractionStatus(m.statusURL(), false, nil)
	fileURLs := fileURLsResult.FileURLs

	require.NoError(t, err)
	assert.Len(t, fileURLs, 1)
	assert.Contains(t, logs.String(), "body_size")
	assertNoManifestPatientID(t, logs.String())
}

func TestTORCHClient_PollWithoutCohortLogsManifest(t *testing.T) {
	m := newManifestTORCH(t, cohortManifest)
	var logs bytes.Buffer
	client := newManifestClient(m, &logs)

	_, err := client.PollExtractionStatus(m.statusURL(), false, nil)

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "pat-alpha-7f3")
}

// unreadableManifests are manifests that parseExtractionResult rejects, one
// for each of its two errors.
var unreadableManifests = map[string]func(host string) string{
	"invalid JSON": func(host string) string {
		return strings.TrimSuffix(cohortManifest(host), "}")
	},
	"unexpected format": func(string) string {
		return `{"resourceType":"Bundle","extension":[` + torchJobExtension + `]}`
	},
}

func TestTORCHClient_UnreadableManifestOfCohortJobGivesNoPatientID(t *testing.T) {
	for name, manifest := range unreadableManifests {
		t.Run(name, func(t *testing.T) {
			m := newManifestTORCH(t, manifest)
			var logs bytes.Buffer
			client := newManifestClient(m, &logs)
			client.MarkCohortJob()

			_, err := client.PollExtractionStatus(m.statusURL(), false, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "can contain patient IDs")
			assertNoManifestPatientID(t, err.Error(), logs.String())
		})
	}
}

func TestTORCHClient_UnreadableManifestWithoutCohortReportsBody(t *testing.T) {
	for name, manifest := range unreadableManifests {
		t.Run(name, func(t *testing.T) {
			m := newManifestTORCH(t, manifest)
			var logs bytes.Buffer
			client := newManifestClient(m, &logs)

			_, err := client.PollExtractionStatus(m.statusURL(), false, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "pat-alpha-7f3")
		})
	}
}

// reattachWithManifest runs the torch step of a job that has a stored job
// handle. TORCH answers the status poll with a manifest that holds patient
// IDs. It returns the log of the step.
func reattachWithManifest(t *testing.T, cohort []byte) string {
	t.Helper()
	m := newManifestTORCH(t, cohortManifest)
	root := t.TempDir()
	crtdlPath := filepath.Join(root, "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath, []byte(testhelpers.CohortCRTDLContent), 0o600))
	config := models.DefaultConfig()
	config.JobsDir = filepath.Join(root, "jobs")
	config.Pipeline.EnabledSteps = []models.StepName{models.StepTorchImport}
	config.Services.TORCH = manifestTORCHConfig(m.server.URL)
	config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)
	var opts []pipeline.JobOption
	if cohort != nil {
		opts = append(opts, pipeline.WithCohort(cohort))
	}

	job, err := pipeline.CreateJob(models.GenerateJobID(), "", crtdlPath, config, logger, opts...)
	require.NoError(t, err)
	job = pipeline.StartJob(job)
	job.TORCHJobID = "job-1"
	job.TORCHExtractionURL = m.statusURL()
	require.NoError(t, pipeline.UpdateJob(config.JobsDir, job))
	logs.Reset()

	err = pipeline.RunStep(models.StepTorchImport, &pipeline.StepContext{
		Job:        job,
		Layout:     services.NewJobLayout(config.JobsDir, job.JobID, config.Pipeline.EnabledSteps),
		Logger:     logger,
		HTTPClient: services.NewHTTPClient(5*time.Second, config.Retry, models.TLSConfig{}, logger),
	})

	require.NoError(t, err)
	assert.Zero(t, m.submits.Load(), "the step must re-attach, not submit")
	assert.Positive(t, m.polls.Load())
	return logs.String()
}

// A job that continues re-attaches to its TORCH job without a submit. The
// client then knows of the cohort only from the job.
func TestImportStep_ReattachOfCohortJobLogsNoPatientIDOfManifest(t *testing.T) {
	logs := reattachWithManifest(t, []byte("pat-alpha-7f3\npat-bravo-9c1\n"))

	assert.Contains(t, logs, "body_size")
	assertNoManifestPatientID(t, logs)
}

func TestImportStep_ReattachWithoutCohortLogsManifest(t *testing.T) {
	logs := reattachWithManifest(t, nil)

	assert.Contains(t, logs, "pat-alpha-7f3")
}
