package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/preflight"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

const handoffViewDefinition = `{"select": [{"column": [{"name": "id", "path": "id", "type": "string"}]}]}`

func handoffLookupTable(url string) string {
	return `{"url": "` + url + `", "resourceType": "Patient", "elements": {"Patient.id": {"viewDefinition": ` + handoffViewDefinition + `}}}`
}

// handoffPreflightInput builds the preflight input of a flattening-only run
// with the given lookup file content.
func handoffPreflightInput(t *testing.T, lookupContent string) (preflight.Input, string) {
	t.Helper()
	server := servicestest.NewFlattenerServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	lookupPath := filepath.Join(t.TempDir(), "flatten-lookup.json")
	require.NoError(t, os.WriteFile(lookupPath, []byte(lookupContent), 0o600))

	config := models.DefaultConfig()
	config.Pipeline.EnabledSteps = []models.StepName{models.StepFlattening}
	config.Services.TORCH.BaseURL = ""
	config.Services.Flattening.LookupPath = lookupPath
	config.Services.Flattening.ServiceURL = server.URL
	jobsDir := t.TempDir()
	config.JobsDir = jobsDir
	return preflight.Input{Config: config, Steps: config.Pipeline.EnabledSteps}, jobsDir
}

func TestRunJobPreflight_ReturnsLookupFileOfPreflight(t *testing.T) {
	in, jobsDir := handoffPreflightInput(t, `{"version": "v1.0.0", "profiles": [`+handoffLookupTable("https://example.com/Patient")+`]}`)
	require.NoError(t, os.MkdirAll(filepath.Join(jobsDir, "job-1"), 0o755))
	logger := lib.NewLogger(lib.LogLevelError)
	defer func() { _ = logger.Close() }()

	lookup, err := runJobPreflight(jobsDir, "job-1", in, logger)

	require.NoError(t, err)
	require.NotNil(t, lookup)
	assert.Equal(t, "v1.0.0", lookup.Version)
	require.Len(t, lookup.Tables, 1)
	assert.Equal(t, "https://example.com/Patient", lookup.Tables[0].URL)
}

func TestRunJobPreflight_ReturnsNoLookupFileOnFailure(t *testing.T) {
	table := handoffLookupTable("https://example.com/Patient")
	in, jobsDir := handoffPreflightInput(t, `{"version": "v2.0.0", "profiles": [`+table+`,`+table+`]}`)
	require.NoError(t, os.MkdirAll(filepath.Join(jobsDir, "job-1"), 0o755))
	logger := lib.NewLogger(lib.LogLevelError)
	defer func() { _ = logger.Close() }()

	lookup, err := runJobPreflight(jobsDir, "job-1", in, logger)

	require.Error(t, err)
	assert.Nil(t, lookup)
}

func TestNewManualStepContext_SetsLookup(t *testing.T) {
	job := &models.PipelineJob{JobID: "job-1", Config: models.ProjectConfig{JobsDir: t.TempDir()}}
	config := &job.Config
	lookup := &services.LookupFile{Version: "v1"}

	ctx, err := newManualStepContext(job, models.StepFlattening, config, lib.NewLogger(lib.LogLevelError), lookup)

	require.NoError(t, err)
	assert.Same(t, lookup, ctx.Lookup)
}

func TestPreflightAndResume_ReturnsLookupFileOfPreflight(t *testing.T) {
	in, jobsDir := handoffPreflightInput(t, `{"version": "v1.0.0", "profiles": [`+handoffLookupTable("https://example.com/Patient")+`]}`)
	jobID := models.GenerateJobID()
	require.NoError(t, os.MkdirAll(filepath.Join(jobsDir, jobID), 0o755))
	job := &models.PipelineJob{
		JobID:       jobID,
		InputSource: "/data",
		InputType:   models.InputTypeLocal,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
		Status:      models.JobStatusInProgress,
		Config:      in.Config,
		CurrentStep: string(models.StepFlattening),
		Steps:       []models.PipelineStep{{Name: models.StepFlattening, Status: models.StepStatusPending}},
	}
	logger := lib.NewLogger(lib.LogLevelError)
	defer func() { _ = logger.Close() }()

	resumed, lookup, done, err := preflightAndResume(&in.Config, job, logger)

	require.NoError(t, err)
	assert.False(t, done)
	assert.Equal(t, jobID, resumed.JobID)
	require.NotNil(t, lookup)
	assert.Equal(t, "v1.0.0", lookup.Version)
}
