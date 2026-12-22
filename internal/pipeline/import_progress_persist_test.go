package pipeline

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func progressJob(jobsDir string, steps ...models.StepName) *models.PipelineJob {
	cfg := models.DefaultConfig()
	cfg.JobsDir = jobsDir
	job := &models.PipelineJob{
		JobID:       "550e8400-e29b-41d4-a716-446655440000",
		InputType:   models.InputTypeCRTDL,
		InputSource: "crtdl.json",
		Status:      models.JobStatusInProgress,
		Config:      cfg,
	}
	for _, name := range steps {
		job.Steps = append(job.Steps, models.PipelineStep{Name: name, Status: models.StepStatusPending})
	}
	return job
}

var sampleProgress = services.TORCHProgress{CohortSize: 100, BatchSize: 50, BatchesTotal: 2, BatchesCompleted: 1}

// Progress belongs to the torch step only: steps in front of it in the job must
// keep their nil progress.
func TestTORCHProgressPersister_OnlyUpdatesTORCHStep(t *testing.T) {
	jobsDir := t.TempDir()
	job := progressJob(jobsDir, models.StepValidation, models.StepTorchImport)
	require.NoError(t, UpdateJob(jobsDir, job))

	handler := torchProgressPersister(job, lib.NewLogger(lib.LogLevelError))
	require.NotNil(t, handler)

	handler(sampleProgress)

	assert.Nil(t, job.Steps[0].Progress, "a non-torch step must not receive TORCH progress")
	require.NotNil(t, job.Steps[1].Progress)
	assert.Equal(t, 1, job.Steps[1].Progress.Completed)
	assert.Equal(t, 2, job.Steps[1].Progress.Total)
	assert.Equal(t, sampleProgress.Summary(), job.Steps[1].Progress.Message)

	reloaded, err := LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	diskStep, found := models.GetStepByName(*reloaded, models.StepTorchImport)
	require.True(t, found)
	require.NotNil(t, diskStep.Progress)
	assert.Equal(t, 1, diskStep.Progress.Completed)
}

// A new batch total is a change of the batch counts, also when the number of
// completed batches stays the same.
func TestTORCHProgressPersister_PersistsChangedTotal(t *testing.T) {
	jobsDir := t.TempDir()
	job := progressJob(jobsDir, models.StepTorchImport)
	require.NoError(t, UpdateJob(jobsDir, job))

	handler := torchProgressPersister(job, lib.NewLogger(lib.LogLevelError))
	require.NotNil(t, handler)

	handler(sampleProgress)
	grown := sampleProgress
	grown.BatchesTotal = 3
	handler(grown)

	reloaded, err := LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	diskStep, found := models.GetStepByName(*reloaded, models.StepTorchImport)
	require.True(t, found)
	require.NotNil(t, diskStep.Progress)
	assert.Equal(t, 1, diskStep.Progress.Completed)
	assert.Equal(t, 3, diskStep.Progress.Total)
}

// Persistence is best effort: an unwritable jobs directory must not stop the
// in-memory progress update, which is what the running step reports.
func TestTORCHProgressPersister_SurvivesWriteFailure(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "jobs")
	require.NoError(t, os.WriteFile(blocked, []byte("not a directory"), 0600))

	job := progressJob(blocked, models.StepTorchImport)
	var logs bytes.Buffer
	handler := torchProgressPersister(job, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs))
	require.NotNil(t, handler)

	assert.NotPanics(t, func() { handler(sampleProgress) })

	require.NotNil(t, job.Steps[0].Progress)
	assert.Equal(t, 1, job.Steps[0].Progress.Completed)
	assert.Contains(t, logs.String(), "failed to persist TORCH progress")

	_, err := LoadJob(blocked, job.JobID)
	assert.Error(t, err, "nothing can be persisted to an unwritable jobs directory")
}

// A job without a torch step has no progress to store.
func TestTORCHProgressPersister_NilWithoutTORCHStep(t *testing.T) {
	job := progressJob(t.TempDir(), models.StepValidation)

	assert.Nil(t, torchProgressPersister(job, lib.NewLogger(lib.LogLevelError)))
}
