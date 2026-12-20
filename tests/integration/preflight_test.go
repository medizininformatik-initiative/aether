package integration

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/preflight"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

const preflightViewDefinition = `{"select": [{"column": [{"name": "family", "path": "name.family", "type": "string"}]}]}`

// writePreflightLookup writes one lookup table per elements object, each with
// the same profile URL.
func writePreflightLookup(t *testing.T, elements ...string) string {
	t.Helper()
	tables := make([]string, 0, len(elements))
	for _, e := range elements {
		tables = append(tables, `{"url": "https://example.com/StructureDefinition/TestProfile", "resourceType": "Patient", "elements": `+e+`}`)
	}
	path := filepath.Join(t.TempDir(), "flatten-lookup.json")
	require.NoError(t, os.WriteFile(path, []byte("["+strings.Join(tables, ",")+"]"), 0o644))
	return path
}

// preflightFlatteningConfig returns a config with the given lookup file.
func preflightFlatteningConfig(lookupPath string, steps ...models.StepName) models.ProjectConfig {
	config := models.DefaultConfig()
	config.Pipeline.EnabledSteps = steps
	config.Services.TORCH.BaseURL = ""
	config.Services.Flattening.LookupPath = lookupPath
	return config
}

func TestPreflightRun_FailsOnBadLookupFileAndReturnsReport(t *testing.T) {
	lookupPath := writePreflightLookup(t,
		`{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.name.missing"]}}`,
		`{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`}}`,
	)
	config := preflightFlatteningConfig(lookupPath, models.StepFlattening)

	res, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup file check failed")
	assert.Contains(t, err.Error(), "before you start the pipeline")
	require.Len(t, res.Lookup.Warnings, 1)
	assert.Equal(t, "unresolved-child", res.Lookup.Warnings[0].Code)
}

func TestPreflightRun_DoesNotReadLookupFileWithoutFlattening(t *testing.T) {
	config := preflightFlatteningConfig(filepath.Join(t.TempDir(), "absent.json"), models.StepLocalImport)

	_, err := preflight.Run(preflight.ForStart(config, ""))

	assert.NoError(t, err)
}

func TestPreflightRun_FailsWhenCRTDLFileIsMissing(t *testing.T) {
	config := preflightFlatteningConfig("", models.StepLocalImport)

	_, err := preflight.Run(preflight.ForStart(config, filepath.Join(t.TempDir(), "missing.json")))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL check failed")
}

func TestPreflightRun_PassesForValidCRTDLFile(t *testing.T) {
	config := preflightFlatteningConfig("", models.StepLocalImport)

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	assert.NoError(t, err)
}

func TestPreflightRun_FailsWhenCRTDLFileIsInvalid(t *testing.T) {
	crtdlPath := filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath, []byte("{"), 0o600))
	config := preflightFlatteningConfig("", models.StepLocalImport)

	_, err := preflight.Run(preflight.ForStart(config, crtdlPath))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL check failed")
}

func TestPreflightRun_SkipsCRTDLChecksWithoutCRTDL(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookup(t, `{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`}}`),
		models.StepTorchImport, models.StepFlattening)
	config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)

	res, err := preflight.Run(preflight.Input{
		Config: config,
		Steps:  []models.StepName{models.StepFlattening},
	})

	require.NoError(t, err)
	assert.Len(t, res.Lookup.Tables, 1)
}

// preflightFixtureLookup holds the profiles of the CRTDL fixture.
const preflightFixtureLookup = `[
	{
		"url": "https://www.medizininformatik-initiative.de/fhir/core/modul-diagnose/StructureDefinition/Diagnose",
		"resourceType": "Condition",
		"elements": {
			"Condition.code": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}},
			"Condition.encounter": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}}
		}
	},
	{
		"url": "https://www.medizininformatik-initiative.de/fhir/core/modul-fall/StructureDefinition/KontaktGesundheitseinrichtung",
		"resourceType": "Encounter",
		"elements": {
			"Encounter.hospitalization": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}}
		}
	}
]`

// mismatchingPreflightLookup lacks the profiles of the CRTDL fixture.
const mismatchingPreflightLookup = `[{"url": "https://example.com/StructureDefinition/TestProfile", "resourceType": "Patient", "elements": {"Patient.name": {"viewDefinition": {"select": [{"column": [{"name": "family", "path": "name.family", "type": "string"}]}]}}}}]`

func writePreflightLookupContent(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flatten-lookup.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestPreflightRun_FailsWhenCRTDLDoesNotMatchLookup(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookupContent(t, mismatchingPreflightLookup), models.StepLocalImport, models.StepFlattening)

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), "modul-diagnose/StructureDefinition/Diagnose")
}

// duplicatingEnrichment fails the check of an unprepared CRTDL: it creates a
// second group with the CSV file name of an existing group.
func duplicatingEnrichment() models.CRTDLPreprocessingConfig {
	return models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:    "https://example.com/StructureDefinition/CreatedProfile",
			CreateIfNotExists: &models.CreateGroupConfig{GroupName: "TyphusDiagnosis"},
			AttributesToAdd:   []models.EnrichmentAttribute{{AttributeRef: "Condition.code"}},
		}},
	}
}

func TestPreflightRun_ParsesPreparedCRTDLWithoutEnrichingAgain(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepFlattening)
	config.Services.CRTDLPreprocessing = duplicatingEnrichment()
	config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)

	unprepared := preflight.ForStart(config, testhelpers.ValidCRTDLFixture)
	_, err := preflight.Run(unprepared)
	require.Error(t, err, "the enrichment must fail on an unprepared CRTDL")

	prepared := unprepared
	prepared.CRTDLPrepared = true
	_, err = preflight.Run(prepared)

	assert.NoError(t, err)
}

func TestPreflightRun_ChecksPreparedCRTDLAgainstLookupWhenFlatteningRemains(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookupContent(t, mismatchingPreflightLookup), models.StepFlattening)
	in := preflight.ForStart(config, testhelpers.ValidCRTDLFixture)
	in.CRTDLPrepared = true

	_, err := preflight.Run(in)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
}

func TestPreflightRun_DoesNotTouchPreparedCRTDLWhenNoRemainingStepReadsIt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "crtdl.json")
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepSend)
	in := preflight.Input{Config: config, Steps: []models.StepName{models.StepSend}, CRTDLPath: missing, CRTDLPrepared: true}
	in.Config.Services.Send.SendAs = models.SendModeS3Upload
	var requests atomic.Int32
	in.Config.Services.Send.S3 = models.S3Config{
		Endpoint: rejectingServer(t, http.StatusOK, &requests), Bucket: "data", Region: "us-east-1",
		AccessKeyID: "key", SecretAccessKey: "secret", UsePathStyle: true,
	}
	t.Setenv("AWS_CA_BUNDLE", "")

	_, err := preflight.Run(in)
	require.NoError(t, err)

	for _, step := range []models.StepName{models.StepTorchImport, models.StepFlattening} {
		in.Steps = []models.StepName{step}
		_, err := preflight.Run(in)
		require.Error(t, err, string(step))
		assert.Contains(t, err.Error(), "CRTDL check failed", string(step))
	}
}

// captureStdout returns what fn writes to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = writer
	t.Cleanup(func() { os.Stdout = original })

	fn()

	require.NoError(t, writer.Close())
	os.Stdout = original
	out, err := io.ReadAll(reader)
	require.NoError(t, err)
	return string(out)
}

func TestPreflightRun_RunsNoCheckWithoutRemainingSteps(t *testing.T) {
	config := preflightFlatteningConfig(filepath.Join(t.TempDir(), "absent.json"), models.StepFlattening, models.StepDIMP)
	config.Services.DIMP.URL = "http://127.0.0.1:1"
	in := preflight.Input{Config: config, CRTDLPath: filepath.Join(t.TempDir(), "absent-crtdl.json")}

	var err error
	out := captureStdout(t, func() { _, err = preflight.Run(in) })

	require.NoError(t, err)
	assert.Empty(t, out)
}

// closedServerURL returns the URL of a server that no longer listens.
func closedServerURL(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	return url
}

func TestPreflightRun_ChecksServicesOfRemainingSteps(t *testing.T) {
	config := preflightFlatteningConfig("", models.StepLocalImport, models.StepDIMP)
	config.Services.DIMP.URL = closedServerURL(t)

	_, err := preflight.Run(preflight.ForStart(config, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DIMP unreachable")

	in := preflight.ForStart(config, "")
	in.Steps = []models.StepName{models.StepLocalImport}
	var runErr error
	out := captureStdout(t, func() { _, runErr = preflight.Run(in) })
	assert.NoError(t, runErr)
	assert.Contains(t, out, "All required services are reachable")
}

// rejectingServer answers each request with status and counts the requests.
func rejectingServer(t *testing.T, status int, requests *atomic.Int32) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestPreflightRun_FailsWhenAServiceRejectsItsCheck(t *testing.T) {
	cases := map[string]struct {
		step      models.StepName
		configure func(*models.ProjectConfig, string)
		want      string
	}{
		"dimp": {models.StepDIMP, func(c *models.ProjectConfig, url string) { c.Services.DIMP.URL = url }, "DIMP check failed"},
		"validation": {models.StepValidation, func(c *models.ProjectConfig, url string) { c.Services.Validation.URL = url },
			"validation service check failed"},
		"send": {models.StepSend, func(c *models.ProjectConfig, url string) {
			c.Services.Send.SendAs = models.SendModeDirectResourceLoad
			c.Services.Send.URL = url
		}, "FHIR send target check failed"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			config := preflightFlatteningConfig("", models.StepLocalImport, tc.step)
			tc.configure(&config, rejectingServer(t, http.StatusNotFound, &requests))

			_, err := preflight.Run(preflight.ForStart(config, ""))

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)

			in := preflight.ForStart(config, "")
			in.Steps = []models.StepName{models.StepLocalImport}
			requests.Store(0)
			_, err = preflight.Run(in)
			require.NoError(t, err)
			assert.Zero(t, requests.Load(), "a service of a step that is not to do gets no request")
		})
	}
}

func TestPreflightRun_FailsWhenTheS3BucketRejectsItsCheck(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", "")
	var requests atomic.Int32
	config := preflightFlatteningConfig("", models.StepLocalImport, models.StepSend)
	config.Services.Send.SendAs = models.SendModeS3Upload
	config.Services.Send.S3 = models.S3Config{
		Endpoint: rejectingServer(t, http.StatusForbidden, &requests), Bucket: "data", Region: "us-east-1",
		AccessKeyID: "key", SecretAccessKey: "wrong", UsePathStyle: true,
	}

	_, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "S3 check failed for bucket data")
	assert.Positive(t, requests.Load())
}

func flattenerServer(t *testing.T, status int, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/metadata" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		requests.Add(1)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(servicestest.FlattenerCapabilityStatement))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func preflightFlattenerURL(t *testing.T) string {
	t.Helper()
	var requests atomic.Int32
	return flattenerServer(t, http.StatusOK, &requests).URL
}

func TestPreflightRun_ChecksFlattenerOnlyWhenFlatteningRemains(t *testing.T) {
	var requests atomic.Int32
	server := flattenerServer(t, http.StatusInternalServerError, &requests)
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepLocalImport, models.StepFlattening)
	config.Services.Flattening.ServiceURL = server.URL
	config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}

	_, err := preflight.Run(preflight.ForStart(config, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "services.flattening.service_url ("+server.URL+")")
	assert.Equal(t, int32(1), requests.Load())

	requests.Store(0)
	in := preflight.ForStart(config, "")
	in.Steps = []models.StepName{models.StepLocalImport}
	_, err = preflight.Run(in)
	require.NoError(t, err)
	assert.Equal(t, int32(0), requests.Load())
}

func TestPreflightRun_PassesWhenFlattenerAnswers(t *testing.T) {
	var requests atomic.Int32
	server := flattenerServer(t, http.StatusOK, &requests)
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepFlattening)
	config.Services.Flattening.ServiceURL = server.URL

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.NoError(t, err)
	assert.Equal(t, int32(1), requests.Load())
}

func TestPreflightRun_FailsWhenFlattenerURLIsMissing(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepFlattening)

	_, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "service_url")
}

func TestPreflightRun_ChecksTORCHOnlyWhenTORCHRemains(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	config := preflightFlatteningConfig("", models.StepTorchImport, models.StepDIMP)
	config.Services.TORCH.BaseURL = server.URL
	config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}

	_, err := preflight.Run(preflight.ForStart(config, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), server.URL+"/fhir/metadata")
	assert.Contains(t, err.Error(), "HTTP 404")
	assert.Contains(t, err.Error(), "services.torch.base_url")

	in := preflight.ForStart(config, "")
	in.Steps = []models.StepName{models.StepLocalImport}
	_, err = preflight.Run(in)
	assert.NoError(t, err)
}

func TestPreflightRun_AcceptsTORCH(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"resourceType":"CapabilityStatement","software":{"name":"Torch"}}`))
	}))
	t.Cleanup(server.Close)
	config := preflightFlatteningConfig("", models.StepTorchImport)
	config.Services.TORCH.BaseURL = server.URL

	_, err := preflight.Run(preflight.ForStart(config, ""))

	assert.NoError(t, err)
}

func TestPreflightRun_DoesNotChangeConfigOrSteps(t *testing.T) {
	config := preflightFlatteningConfig("", models.StepLocalImport, models.StepDIMP)
	config.Services.DIMP.URL = closedServerURL(t)
	in := preflight.ForStart(config, "")
	in.Steps = []models.StepName{models.StepLocalImport}

	_, err := preflight.Run(in)

	require.NoError(t, err)
	assert.Equal(t, []models.StepName{models.StepLocalImport, models.StepDIMP}, config.Pipeline.EnabledSteps)
	assert.Equal(t, []models.StepName{models.StepLocalImport}, in.Steps)
}

func preflightJob(t *testing.T) models.PipelineJob {
	t.Helper()
	job := models.PipelineJob{JobID: "job-1", Config: models.DefaultConfig()}
	job.Config.JobsDir = t.TempDir()
	job.Config.Pipeline.EnabledSteps = []models.StepName{models.StepTorchImport, models.StepDIMP, models.StepFlattening, models.StepSend}
	job.Steps = []models.PipelineStep{
		{Name: models.StepTorchImport, Status: models.StepStatusCompleted},
		{Name: models.StepDIMP, Status: models.StepStatusFailed},
		{Name: models.StepFlattening, Status: models.StepStatusPending},
		{Name: models.StepSend, Status: models.StepStatusPending},
		{Name: models.StepWait, Status: models.StepStatusPending},
	}
	return job
}

func TestPreflightForJob_UsesEnabledStepsThatAreNotCompleted(t *testing.T) {
	job := preflightJob(t)
	job.Config.Pipeline.EnabledSteps = job.Config.Pipeline.EnabledSteps[:3]

	in := preflight.ForJob(job)

	assert.Equal(t, []models.StepName{models.StepDIMP, models.StepFlattening}, in.Steps)
	assert.Equal(t, job.Config, in.Config)
}

func TestPreflightForJob_UsesStepThatIsInProgress(t *testing.T) {
	job := preflightJob(t)
	job.Steps[0].Status = models.StepStatusInProgress

	in := preflight.ForJob(job)

	assert.Contains(t, in.Steps, models.StepTorchImport)
}

func TestPreflightForJob_SkipsEnabledStepThatTheJobLacks(t *testing.T) {
	job := preflightJob(t)
	job.Steps = job.Steps[:2]

	in := preflight.ForJob(job)

	assert.Equal(t, []models.StepName{models.StepDIMP}, in.Steps)
}

func TestPreflightForJob_MarksPreparedCRTDL(t *testing.T) {
	job := preflightJob(t)
	jobDir := services.GetJobDir(job.Config.JobsDir, job.JobID)
	cases := []struct {
		path     string
		prepared bool
	}{
		{filepath.Join(jobDir, "crtdl.json"), true},
		{filepath.Join(jobDir, "enriched-crtdl.json"), true},
		{filepath.Join(jobDir, "other.json"), false},
		{testhelpers.ValidCRTDLFixture, false},
		{"", false},
	}
	for _, tc := range cases {
		job.CRTDLPath = tc.path
		in := preflight.ForJob(job)
		assert.Equal(t, tc.path, in.CRTDLPath)
		assert.Equal(t, tc.prepared, in.CRTDLPrepared, tc.path)
	}
}

func TestPreflightForJob_DoesNotChangeJob(t *testing.T) {
	job := preflightJob(t)
	enabled := slices.Clone(job.Config.Pipeline.EnabledSteps)
	steps := slices.Clone(job.Steps)

	in := preflight.ForJob(job)
	in.Steps[0] = models.StepWait

	assert.Equal(t, enabled, job.Config.Pipeline.EnabledSteps)
	assert.Equal(t, steps, job.Steps)
}

func TestPreflightForStep_UsesOnlyThatStepAlsoWhenCompleted(t *testing.T) {
	job := preflightJob(t)
	job.CRTDLPath = filepath.Join(services.GetJobDir(job.Config.JobsDir, job.JobID), "crtdl.json")

	in := preflight.ForStep(job, models.StepTorchImport)

	assert.Equal(t, []models.StepName{models.StepTorchImport}, in.Steps)
	assert.Equal(t, job.Config, in.Config)
	assert.Equal(t, job.CRTDLPath, in.CRTDLPath)
	assert.True(t, in.CRTDLPrepared)
}

func TestPreflightRun_NamesPreparedCRTDLOfJobInAdvice(t *testing.T) {
	job := preflightJob(t)
	job.CRTDLPath = filepath.Join(services.GetJobDir(job.Config.JobsDir, job.JobID), "crtdl.json")

	_, err := preflight.Run(preflight.ForStep(job, models.StepTorchImport))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL check failed")
	assert.Contains(t, err.Error(), "Correct the CRTDL file "+job.CRTDLPath)
	assert.NotContains(t, err.Error(), "start the pipeline")
}

func TestPreflightRun_NamesConfigOfJobInTORCHAdvice(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	job := preflightJob(t)
	job.Config.Services.TORCH.BaseURL = server.URL
	job.Config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}

	_, err := preflight.Run(preflight.ForStep(job, models.StepTorchImport))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.torch.base_url")
	assert.Contains(t, err.Error(), services.GetStateFilePath(job.Config.JobsDir, job.JobID))
	assert.NotContains(t, err.Error(), "start the pipeline")
}

func TestPreflightRun_NamesLookupFileOfJobInAdvice(t *testing.T) {
	job := preflightJob(t)
	job.Config.Services.Flattening.LookupPath = writePreflightLookupContent(t, "not json")

	_, err := preflight.Run(preflight.ForStep(job, models.StepFlattening))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Correct the lookup file "+job.Config.Services.Flattening.LookupPath)
	assert.NotContains(t, err.Error(), "start the pipeline")
}

func TestPreflightRun_NamesConfigOfJobInFlattenerAdvice(t *testing.T) {
	job := preflightJob(t)
	job.Config.Services.Flattening.LookupPath = writePreflightLookup(t, `{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`}}`)
	job.Config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)
	job.Config.Services.Flattening.Formats = []string{"xlsx"}

	_, err := preflight.Run(preflight.ForStep(job, models.StepFlattening))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), services.GetStateFilePath(job.Config.JobsDir, job.JobID))
	assert.NotContains(t, err.Error(), "start the pipeline")
}

func TestPreflightRun_NamesConfigOfJobInPreprocessingAdvice(t *testing.T) {
	job := preflightJob(t)
	job.CRTDLPath = testhelpers.ValidCRTDLFixture
	job.Config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled:         true,
		EnrichmentsPath: filepath.Join(t.TempDir(), "missing-enrichments.json"),
	}

	_, err := preflight.Run(preflight.ForStep(job, models.StepDIMP))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.crtdl_preprocessing")
	assert.Contains(t, err.Error(), services.GetStateFilePath(job.Config.JobsDir, job.JobID))
	assert.NotContains(t, err.Error(), "start the pipeline")
}

const preflightDiagnoseURL = "https://www.medizininformatik-initiative.de/fhir/core/modul-diagnose/StructureDefinition/Diagnose"

// preflightStartConfig returns a config with the flattening step, a lookup that
// matches the CRTDL fixture and a flattener that answers.
func preflightStartConfig(t *testing.T) models.ProjectConfig {
	t.Helper()
	config := preflightFlatteningConfig(writePreflightLookupContent(t, preflightFixtureLookup), models.StepLocalImport, models.StepFlattening)
	config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)
	config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}
	return config
}

func TestPreflightRun_FailsWhenServiceIsNotAFlattener(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"resourceType":"CapabilityStatement","rest":[{"mode":"server","resource":[{"type":"Patient"}]}]}`))
	}))
	t.Cleanup(server.Close)
	config := preflightStartConfig(t)
	config.Services.Flattening.ServiceURL = server.URL

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "is not a flattener")
}

func TestPreflightRun_FailsWhenFlattenerRefusesConnection(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.Flattening.ServiceURL = closedServerURL(t)

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "does not answer at")
}

func TestPreflightRun_DoesNotProbeFlattenerWhenCRTDLDoesNotMatchLookup(t *testing.T) {
	var requests atomic.Int32
	server := flattenerServer(t, http.StatusOK, &requests)
	config := preflightStartConfig(t)
	config.Services.Flattening.ServiceURL = server.URL
	config.Services.Flattening.LookupPath = writePreflightLookupContent(t, mismatchingPreflightLookup)

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Equal(t, int32(0), requests.Load())
}

func TestPreflightRun_DoesNotCheckCRTDLAgainstLookupWithoutFlattening(t *testing.T) {
	config := preflightFlatteningConfig(writePreflightLookupContent(t, mismatchingPreflightLookup), models.StepLocalImport)

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	assert.NoError(t, err)
}

func TestPreflightRun_FailsWhenLookupFileIsMissing(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.Flattening.LookupPath = filepath.Join(t.TempDir(), "missing.json")

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup file check failed")
}

func TestPreflightRun_RejectsLookupFileThatIsNotJSON(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.Flattening.LookupPath = writePreflightLookupContent(t, "not json")

	_, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup")
}

func TestPreflightRun_ChecksCRTDLAgainstObjectFormLookup(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.Flattening.LookupPath = writePreflightLookupContent(t, `{"version": "v2.0.0", "profiles": `+preflightFixtureLookup+`}`)

	res, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", res.Lookup.Version)
	assert.Len(t, res.Lookup.Tables, 2)
}

func TestPreflightRun_ChecksEnrichedCRTDLAgainstLookup(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:  preflightDiagnoseURL,
			AttributesToAdd: []models.EnrichmentAttribute{{AttributeRef: "Condition.enriched"}},
		}},
	}

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), "Condition.enriched")
}

func TestPreflightRun_ChecksGroupThatEnrichmentCreates(t *testing.T) {
	const newProfile = "https://example.com/StructureDefinition/CreatedProfile"
	config := preflightStartConfig(t)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:    newProfile,
			CreateIfNotExists: &models.CreateGroupConfig{GroupName: "Created"},
			AttributesToAdd:   []models.EnrichmentAttribute{{AttributeRef: "Condition.code"}},
		}},
	}

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), newProfile)
}

func TestPreflightRun_ReportsEnrichmentErrorAsPreprocessingProblem(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled:         true,
		EnrichmentsPath: filepath.Join(t.TempDir(), "missing-enrichments.json"),
	}

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Correct services.crtdl_preprocessing before you start the pipeline")
	assert.NotContains(t, err.Error(), "Correct the CRTDL file")
}

func TestPreflightRun_FailsWhenEnrichmentProducesInvalidCRTDL(t *testing.T) {
	config := preflightStartConfig(t)
	config.Services.CRTDLPreprocessing = duplicatingEnrichment()

	_, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate-csv-filename")
	assert.Contains(t, err.Error(), "services.crtdl_preprocessing")
}

// parentMismatchLookup is a valid lookup file with two parent-not-prefix
// findings: "Patient.other" and "Patient.extra" do not extend "Patient.name".
func parentMismatchLookup(t *testing.T) string {
	t.Helper()
	return writePreflightLookup(t, `{
		"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.other", "Patient.extra"]},
		"Patient.other": {"viewDefinition": `+preflightViewDefinition+`},
		"Patient.extra": {"viewDefinition": `+preflightViewDefinition+`}
	}`)
}

// runAndLog runs the preflight for a flattening-only start and logs the report.
func runAndLog(t *testing.T, lookupPath string, logger *lib.Logger) error {
	t.Helper()
	config := preflightFlatteningConfig(lookupPath, models.StepFlattening)
	config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)
	res, err := preflight.Run(preflight.ForStart(config, ""))
	preflight.LogLookupReport(res.Lookup, logger)
	return err
}

func TestPreflightLogLookupReport_SummarizesWarningsInOneLine(t *testing.T) {
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &logOutput)

	require.NoError(t, runAndLog(t, parentMismatchLookup(t), logger))

	output := logOutput.String()
	assert.Equal(t, 1, strings.Count(output, "\n"))
	assert.Contains(t, output, "[WARN]")
	assert.Contains(t, output, "parent-not-prefix 2")
	assert.NotContains(t, output, "Patient.other")
}

func TestPreflightLogLookupReport_PutsAllCodesInOneWarnLine(t *testing.T) {
	lookupPath := writePreflightLookup(t, `{
		"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.name.missing", "Patient.other", "Patient.extra"]},
		"Patient.other": {"viewDefinition": `+preflightViewDefinition+`},
		"Patient.extra": {"viewDefinition": `+preflightViewDefinition+`}
	}`)
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &logOutput)

	require.NoError(t, runAndLog(t, lookupPath, logger))

	output := logOutput.String()
	assert.Equal(t, 1, strings.Count(output, "\n"))
	assert.Contains(t, output, "unresolved-child 1")
	assert.Contains(t, output, "parent-not-prefix 2")
}

func TestPreflightLogLookupReport_LogsNothingForCleanFile(t *testing.T) {
	lookupPath := writePreflightLookup(t, `{
		"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.name.family"]},
		"Patient.name.family": {"viewDefinition": `+preflightViewDefinition+`}
	}`)
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logOutput)

	require.NoError(t, runAndLog(t, lookupPath, logger))

	assert.Empty(t, logOutput.String())
}

func TestPreflightLogLookupReport_LogsWarningsOfFailedRun(t *testing.T) {
	lookupPath := writePreflightLookup(t,
		`{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.name.missing"]}}`,
		`{"Patient.name": {"viewDefinition": `+preflightViewDefinition+`}}`,
	)
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &logOutput)

	err := runAndLog(t, lookupPath, logger)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
	assert.Contains(t, logOutput.String(), "unresolved-child 1")
}

func TestPreflightLogLookupReport_LogsLocationsAtDebug(t *testing.T) {
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logOutput)

	require.NoError(t, runAndLog(t, parentMismatchLookup(t), logger))

	output := logOutput.String()
	assert.Contains(t, output, "[WARN]")
	assert.Contains(t, output, "[DEBUG]")
	assert.Contains(t, output, "Patient.other")
	assert.Contains(t, output, "Patient.extra")
}

func TestPreflightLogLookupReport_WritesLocationsToJobLogWithoutVerbose(t *testing.T) {
	var console bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &console)
	jobLog := filepath.Join(t.TempDir(), "job.log")
	require.NoError(t, logger.AttachJobLogFile(jobLog))
	t.Cleanup(func() { _ = logger.Close() })

	require.NoError(t, runAndLog(t, parentMismatchLookup(t), logger))

	assert.NotContains(t, console.String(), "Patient.other")
	fileContent, err := os.ReadFile(jobLog)
	require.NoError(t, err)
	assert.Contains(t, string(fileContent), "parent-not-prefix 2")
	assert.Contains(t, string(fileContent), "Patient.other")
}

func TestPreflightLogLookupReport_LogsVersion(t *testing.T) {
	cases := []struct {
		name    string
		version string
		logged  bool
	}{
		{"with version", "v1.2.3", true},
		{"with empty version", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logOutput bytes.Buffer
			logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &logOutput)

			preflight.LogLookupReport(&services.LookupFile{Version: tc.version}, logger)

			output := logOutput.String()
			if tc.logged {
				assert.Contains(t, output, "[INFO]")
				assert.Contains(t, output, "Lookup file version")
				assert.Contains(t, output, "v1.2.3")
			} else {
				assert.NotContains(t, output, "Lookup file version")
			}
		})
	}
}

func TestPreflightRun_ReturnsLookupReportWhenCRTDLDoesNotMatchLookup(t *testing.T) {
	config := preflightFlatteningConfig(parentMismatchLookup(t), models.StepLocalImport, models.StepFlattening)

	res, err := preflight.Run(preflight.ForStart(config, testhelpers.ValidCRTDLFixture))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	require.Len(t, res.Lookup.Warnings, 1)
	assert.Equal(t, "parent-not-prefix", res.Lookup.Warnings[0].Code)
}

func TestPreflightRun_ReturnsLookupFileWithTablesVersionAndWarnings(t *testing.T) {
	lookupPath := writePreflightLookupContent(t, `{"version": "v4.0.0", "profiles": [{
		"url": "https://example.com/StructureDefinition/TestProfile",
		"resourceType": "Patient",
		"elements": {
			"Patient.name": {"viewDefinition": `+preflightViewDefinition+`, "children": ["Patient.other"]},
			"Patient.other": {"viewDefinition": `+preflightViewDefinition+`}
		}
	}]}`)
	config := preflightFlatteningConfig(lookupPath, models.StepFlattening)
	config.Services.Flattening.ServiceURL = preflightFlattenerURL(t)

	res, err := preflight.Run(preflight.ForStart(config, ""))

	require.NoError(t, err)
	require.NotNil(t, res.Lookup)
	assert.Equal(t, "v4.0.0", res.Lookup.Version)
	require.Len(t, res.Lookup.Warnings, 1)
	assert.Equal(t, "parent-not-prefix", res.Lookup.Warnings[0].Code)
	require.Len(t, res.Lookup.Tables, 1)
	assert.Equal(t, "Patient.name", res.Lookup.Tables[0].Elements["Patient.other"].Parent)
}

func TestPreflightRun_LeavesLookupNilWhenLookupFileIsNotReadable(t *testing.T) {
	config := preflightFlatteningConfig(filepath.Join(t.TempDir(), "absent.json"), models.StepFlattening)

	res, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Nil(t, res.Lookup)
}

func TestPreflightLogLookupReport_LogsNothingForNilFile(t *testing.T) {
	var logOutput bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logOutput)

	preflight.LogLookupReport(nil, logger)

	assert.Empty(t, logOutput.String())
}

func TestPreflightRun_FailsWhenCACertFileIsMissing(t *testing.T) {
	caPath := filepath.Join(t.TempDir(), "missing-ca.pem")
	config := preflightFlatteningConfig("", models.StepLocalImport)
	config.TLS.CACertPath = caPath

	_, err := preflight.Run(preflight.ForStart(config, ""))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "TLS configuration check failed")
	assert.Contains(t, err.Error(), caPath)
	assert.Contains(t, err.Error(), "tls.ca_cert_path")
}
