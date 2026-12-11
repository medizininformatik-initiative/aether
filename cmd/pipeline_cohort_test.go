package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/mocktorch"
)

const cohortFileContent = "pat-alpha-7f3\nPatient/pat-bravo-9c1\n\npat-charlie-2d5\n"

var cohortFileIDs = []string{"pat-alpha-7f3", "Patient/pat-bravo-9c1", "pat-charlie-2d5"}

// cohortTORCH wraps the mock TORCH, records the body of each $extract-data
// request, and can answer a submit itself through override and a status poll
// through statusOverride.
type cohortTORCH struct {
	mu             sync.Mutex
	bodies         [][]byte
	override       func(w http.ResponseWriter) bool
	statusOverride func(w http.ResponseWriter) bool
	server         *httptest.Server
}

func newCohortTORCH(t *testing.T) *cohortTORCH {
	t.Helper()
	mock := mocktorch.New(mocktorch.Config{CohortSize: 3, BatchSize: 3, PollsPerBatch: 1}).Handler()
	c := &cohortTORCH{}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/fhir/$extract-data" {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			r.Body = io.NopCloser(bytes.NewReader(body))
			c.mu.Lock()
			c.bodies = append(c.bodies, body)
			override := c.override
			c.mu.Unlock()
			if override != nil && override(w) {
				return
			}
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/fhir/__status/") {
			c.mu.Lock()
			statusOverride := c.statusOverride
			c.mu.Unlock()
			if statusOverride != nil && statusOverride(w) {
				return
			}
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *cohortTORCH) setOverride(f func(w http.ResponseWriter) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.override = f
}

func (c *cohortTORCH) setStatusOverride(f func(w http.ResponseWriter) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.statusOverride = f
}

func (c *cohortTORCH) recorded() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.bodies...)
}

// torchStartYAML sets a short extraction_timeout: if no submit reaches TORCH,
// the poll then ends in seconds, not after the default of 30 minutes.
func torchStartYAML(baseURL string) string {
	return "services:\n  torch:\n    base_url: \"" + baseURL + "\"\n    polling_interval: 1s\n    max_polling_interval: 1s\n    extraction_timeout: 20s\n" +
		"retry:\n  max_attempts: 1\n" +
		"pipeline:\n  enabled_steps:\n    - torch\n"
}

func writeCohortFileFor(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "my-cohort.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

// patientParameters decodes a recorded request body into its parameter names
// and the values of the patient parameters.
func patientParameters(t *testing.T, body []byte) (names, patients []string) {
	t.Helper()
	var req struct {
		Parameter []struct {
			Name        string `json:"name"`
			ValueString string `json:"valueString"`
		} `json:"parameter"`
	}
	require.NoError(t, json.Unmarshal(body, &req))
	for _, p := range req.Parameter {
		names = append(names, p.Name)
		if p.Name == "patient" {
			patients = append(patients, p.ValueString)
		}
	}
	return names, patients
}

func TestRunPipelineStart_CohortFileSendsPatientIDsToTORCH(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	cohortFile = writeCohortFileFor(t, cohortFileContent)

	require.NoError(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}))

	job := loadOnlyJob(t, jobsDir)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
	bodies := torch.recorded()
	require.Len(t, bodies, 1)
	names, patients := patientParameters(t, bodies[0])
	assert.Equal(t, []string{"crtdl", "patient", "patient", "patient"}, names)
	assert.Equal(t, cohortFileIDs, patients)

	copyPath := filepath.Join(services.GetJobDir(jobsDir, job.JobID), "cohort.txt")
	assert.Equal(t, copyPath, job.CohortPath)
	copied, err := os.ReadFile(copyPath)
	require.NoError(t, err)
	assert.Equal(t, cohortFileContent, string(copied))

	state, err := os.ReadFile(services.GetStateFilePath(jobsDir, job.JobID))
	require.NoError(t, err)
	assert.Contains(t, string(state), copyPath)
	assert.NotContains(t, string(state), cohortFile)
	for _, id := range cohortFileIDs {
		assert.NotContains(t, string(state), id)
	}
	jobLog, err := os.ReadFile(services.GetJobLogFilePath(jobsDir, job.JobID))
	require.NoError(t, err)
	require.NotEmpty(t, jobLog)
	for _, id := range []string{"pat-alpha-7f3", "pat-bravo-9c1", "pat-charlie-2d5"} {
		assert.NotContains(t, string(jobLog), id, "job.log records DEBUG, thus also the completion manifest")
	}
}

func TestRunPipelineStart_UnreadableManifestLeavesNoPatientIDInStateOrLogs(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	torch.setStatusOverride(func(w http.ResponseWriter) bool {
		_, _ = w.Write([]byte(`{"resourceType":"Bundle","extension":[{"url":"https://torch.mii.de/fhir/StructureDefinition/torch-job",` +
			`"valueObject":{"parameters":{"paramBatch":["pat-alpha-7f3","pat-bravo-9c1","pat-charlie-2d5"]}}}]}`))
		return true
	})
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	cohortFile = writeCohortFileFor(t, cohortFileContent)

	var err error
	out := captureStdout(t, func() {
		err = runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture})
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected response format")
	job := loadOnlyJob(t, jobsDir)
	assert.Equal(t, models.JobStatusFailed, job.Status)
	state, readErr := os.ReadFile(services.GetStateFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	assert.Contains(t, string(state), "unexpected response format")
	jobLog, readErr := os.ReadFile(services.GetJobLogFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	for _, id := range []string{"pat-alpha-7f3", "pat-bravo-9c1", "pat-charlie-2d5"} {
		assert.NotContains(t, err.Error(), id)
		assert.NotContains(t, out, id)
		assert.NotContains(t, string(state), id)
		assert.NotContains(t, string(jobLog), id)
	}
}

func TestRunPipelineStart_CohortFileRejectionsCreateNoJob(t *testing.T) {
	const torchOnly = "services:\n  torch:\n    base_url: \"http://127.0.0.1:1\"\npipeline:\n  enabled_steps:\n    - torch\n"
	validCohort := cohortFileContent
	cases := []struct {
		name       string
		yaml       string
		allowHTTP  bool
		cohortPath func(t *testing.T) string
		input      func(t *testing.T) string
		wantErr    string
	}{
		{"empty file", torchOnly, false, func(t *testing.T) string { return writeCohortFileFor(t, "") }, nil, "invalid --cohort-file"},
		{"only blank lines", torchOnly, false, func(t *testing.T) string { return writeCohortFileFor(t, "\n \n\t\n") }, nil, "invalid --cohort-file"},
		{"malformed line", torchOnly, false, func(t *testing.T) string { return writeCohortFileFor(t, "pat-alpha-7f3\nGroup/pat-bravo-9c1\n") }, nil, "line 2"},
		{"duplicate ID", torchOnly, false, func(t *testing.T) string {
			return writeCohortFileFor(t, "pat-alpha-7f3\nPatient/pat-alpha-7f3\n")
		}, nil, "line 2 repeats the patient ID of line 1"},
		{"missing file", torchOnly, false, func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent.txt") }, nil, "invalid --cohort-file"},
		{"TORCH result URL input", torchOnly, false, func(t *testing.T) string { return writeCohortFileFor(t, validCohort) },
			func(t *testing.T) string { return "http://127.0.0.1:1/fhir/extraction/job-1" }, "--cohort-file requires a job that submits the CRTDL to TORCH"},
		{"local import", "pipeline:\n  enabled_steps:\n    - local_import\n", false, func(t *testing.T) string { return writeCohortFileFor(t, validCohort) },
			func(t *testing.T) string { return writeImportDir(t) }, "--cohort-file requires a job that submits the CRTDL to TORCH"},
		{"http import", "pipeline:\n  enabled_steps:\n    - http_import\n", true, func(t *testing.T) string { return writeCohortFileFor(t, validCohort) },
			func(t *testing.T) string { return "http://example.org/data" }, "--cohort-file requires a job that submits the CRTDL to TORCH"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			startFlags(t, "", "", tc.allowHTTP)
			configPath, jobsDir := writeStartConfig(t, tc.yaml)
			cohortFile = tc.cohortPath(t)
			args := []string{configPath, startCRTDLFixture}
			if tc.input != nil {
				args = append(args, tc.input(t))
			}

			err := runPipelineStart(pipelineStartCmd, args)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
			for _, id := range []string{"pat-alpha-7f3", "pat-bravo-9c1", "pat-charlie-2d5"} {
				assert.NotContains(t, err.Error(), id)
			}
			entries, readErr := os.ReadDir(jobsDir)
			if readErr != nil {
				assert.ErrorIs(t, readErr, os.ErrNotExist)
			} else {
				assert.Empty(t, entries)
			}
		})
	}
}

func TestRunPipelineContinue_ResubmitsCohortFromJobCopyAfterFailedSubmit(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	torch.setOverride(func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	})
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	cohortFile = writeCohortFileFor(t, cohortFileContent)
	original := cohortFile

	require.Error(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}))

	job := loadOnlyJob(t, jobsDir)
	assert.Equal(t, models.JobStatusFailed, job.Status)
	assert.Empty(t, job.TORCHJobID)
	require.NoError(t, os.Remove(original))
	torch.setOverride(nil)
	cohortFile = ""

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, job.JobID}))

	done, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, done.Status)
	bodies := torch.recorded()
	require.Len(t, bodies, 2)
	for _, body := range bodies {
		names, patients := patientParameters(t, body)
		assert.Equal(t, []string{"crtdl", "patient", "patient", "patient"}, names)
		assert.Equal(t, cohortFileIDs, patients)
	}
}

func TestRunPipelineContinue_CohortFileWithByteOrderMarkSendsIDsWithoutIt(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	torch.setOverride(func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	})
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	content := "\xEF\xBB\xBF" + cohortFileContent
	cohortFile = writeCohortFileFor(t, content)

	require.Error(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}))

	job := loadOnlyJob(t, jobsDir)
	copied, err := os.ReadFile(job.CohortPath)
	require.NoError(t, err)
	assert.Equal(t, content, string(copied), "the copy keeps the original bytes")
	torch.setOverride(nil)
	cohortFile = ""

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, job.JobID}))

	bodies := torch.recorded()
	require.Len(t, bodies, 2)
	for _, body := range bodies {
		_, patients := patientParameters(t, body)
		assert.Equal(t, cohortFileIDs, patients)
	}
}

func TestRunPipelineStart_RejectedSubmitLeavesNoPatientIDInStateOrLogs(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	torch.setOverride(func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"issue":[{"diagnostics":"unknown patient pat-bravo-9c1"}]}`))
		return true
	})
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	cohortFile = writeCohortFileFor(t, cohortFileContent)

	var err error
	out := captureStdout(t, func() {
		err = runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture})
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "400")
	job := loadOnlyJob(t, jobsDir)
	assert.Equal(t, models.JobStatusFailed, job.Status)
	state, readErr := os.ReadFile(services.GetStateFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	jobLog, readErr := os.ReadFile(services.GetJobLogFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	require.NotEmpty(t, jobLog)
	for _, id := range []string{"pat-alpha-7f3", "pat-bravo-9c1", "pat-charlie-2d5"} {
		assert.NotContains(t, err.Error(), id)
		assert.NotContains(t, out, id)
		assert.NotContains(t, string(state), id)
		assert.NotContains(t, string(jobLog), id)
	}
	assert.NotContains(t, string(state), "diagnostics", "state must not hold the TORCH response body")
}

func TestRunPipelineStart_RejectedSubmitWithoutCohortKeepsResponseBodyInStateAndLog(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	torch.setOverride(func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("crtdl rejected: reason-zz9"))
		return true
	})
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))

	err := runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason-zz9")
	job := loadOnlyJob(t, jobsDir)
	state, readErr := os.ReadFile(services.GetStateFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	jobLog, readErr := os.ReadFile(services.GetJobLogFilePath(jobsDir, job.JobID))
	require.NoError(t, readErr)
	assert.Contains(t, string(state), "reason-zz9")
	assert.Contains(t, string(jobLog), "reason-zz9")
}
