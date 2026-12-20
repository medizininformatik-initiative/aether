package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// recordingDIMPServer is a mock DIMP service that records the ID of each
// resource it receives.
type recordingDIMPServer struct {
	*httptest.Server
	mu          sync.Mutex
	receivedIDs []string
}

func newRecordingDIMPServer(t *testing.T) *recordingDIMPServer {
	t.Helper()
	s := &recordingDIMPServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var resource map[string]any
		if err := json.NewDecoder(r.Body).Decode(&resource); err != nil {
			http.Error(w, "Failed to decode request", http.StatusBadRequest)
			return
		}
		id, _ := resource["id"].(string)
		s.mu.Lock()
		s.receivedIDs = append(s.receivedIDs, id)
		s.mu.Unlock()

		resource["id"] = "pseudo-" + id
		w.Header().Set("Content-Type", "application/fhir+json")
		_ = json.NewEncoder(w).Encode(resource)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *recordingDIMPServer) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.receivedIDs...)
}

// TestDIMPResumeAfterInterrupt verifies that a DIMP step that resumes after an
// interrupt does not send a file again when its output file already exists.
func TestDIMPResumeAfterInterrupt(t *testing.T) {
	dimpServer := newRecordingDIMPServer(t)

	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0755))

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Services: models.ServiceConfig{
			DIMP: models.DIMPConfig{
				URL: dimpServer.URL,
			},
		},
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepLocalImport, models.StepDIMP},
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 100,
			MaxBackoffMs:     1000,
		},
	}

	logger := lib.NewLogger(lib.LogLevelDebug)
	job, err := pipeline.CreateJob(models.GenerateJobID(), "test-input", "", config, logger)
	require.NoError(t, err)

	importDir := filepath.Join(jobsDir, job.JobID, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))

	// Each file has its own resource IDs, so the server can tell which file a
	// request comes from.
	inputs := map[string]string{
		"patient.ndjson": `{"resourceType":"Patient","id":"patient-1"}
{"resourceType":"Patient","id":"patient-2"}
`,
		"observation.ndjson": `{"resourceType":"Observation","id":"observation-1"}
{"resourceType":"Observation","id":"observation-2"}
`,
		"condition.ndjson": `{"resourceType":"Condition","id":"condition-1"}
{"resourceType":"Condition","id":"condition-2"}
`,
	}
	for filename, content := range inputs {
		require.NoError(t, os.WriteFile(filepath.Join(importDir, filename), []byte(content), 0644))
	}

	job = pipeline.StartJob(job)
	importStep, _ := models.GetStepByName(*job, models.StepLocalImport)
	importStep = models.CompleteStep(importStep, len(inputs), 300)
	*job = models.ReplaceStep(*job, importStep)
	require.NoError(t, pipeline.UpdateJob(jobsDir, job))

	advancedJob, err := pipeline.AdvanceToNextStep(job)
	require.NoError(t, err)
	testhelpers.StartStepInJob(t, advancedJob, models.StepDIMP)
	require.NoError(t, pipeline.UpdateJob(jobsDir, advancedJob))

	// The interrupted run completed patient.ndjson only.
	outputDir := filepath.Join(jobsDir, job.JobID, "dimp")
	require.NoError(t, os.MkdirAll(outputDir, 0755))
	completedOutput := filepath.Join(outputDir, "dimped_patient.ndjson")
	completedContent := []byte(`{"resourceType":"Patient","id":"pseudo-from-interrupted-run"}
`)
	require.NoError(t, os.WriteFile(completedOutput, completedContent, 0644))

	dimpStep, _ := models.GetStepByName(*advancedJob, models.StepDIMP)
	assert.Equal(t, models.StepStatusInProgress, dimpStep.Status)
	assert.Equal(t, 0, dimpStep.FilesProcessed)

	reloadedJob, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)

	jobDir := filepath.Join(jobsDir, job.JobID)
	require.NoError(t, runPipelineStep(models.StepDIMP, reloadedJob, jobDir, logger))

	assert.ElementsMatch(t,
		[]string{"observation-1", "observation-2", "condition-1", "condition-2"},
		dimpServer.ids(),
		"DIMP must receive only the resources of the files without output")

	gotContent, err := os.ReadFile(completedOutput)
	require.NoError(t, err)
	assert.Equal(t, string(completedContent), string(gotContent),
		"the output of the completed file must not change")

	for filename := range inputs {
		_, err := os.Stat(filepath.Join(outputDir, "dimped_"+filename))
		assert.NoError(t, err, "Expected %s to exist after DIMP resume", filename)
	}
}
