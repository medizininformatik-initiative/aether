package pipeline_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestStopIdleJob_StopsAndCancelsTORCHJob(t *testing.T) {
	for _, status := range []models.JobStatus{models.JobStatusInProgress, models.JobStatusStopped} {
		t.Run(string(status), func(t *testing.T) {
			job, cancels := testhelpers.IdleJobWithStatus(t, status, http.StatusOK)

			err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

			require.NoError(t, err)
			assert.EqualValues(t, 1, cancels.Load())
			reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
			require.NoError(t, err)
			assert.Equal(t, models.JobStatusStopped, reloaded.Status)
		})
	}
}

func TestStopIdleJob_WaitingJobIsStopped(t *testing.T) {
	job, cancels := testhelpers.IdleJobWithStatus(t, models.JobStatusWaiting, http.StatusOK)
	job.Steps[0] = models.CompleteStep(job.Steps[0], 1, 1)
	job.CurrentStep = string(models.StepDIMP)
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))

	err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

	require.NoError(t, err)
	assert.Zero(t, cancels.Load())
	reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, reloaded.Status)
}

func TestStopIdleJob_EndedJobIsAnError(t *testing.T) {
	for _, status := range []models.JobStatus{models.JobStatusCompleted, models.JobStatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			job, cancels := testhelpers.IdleJobWithStatus(t, status, http.StatusOK)

			err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "is already "+string(status))
			assert.Zero(t, cancels.Load())
			reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
			require.NoError(t, err)
			assert.Equal(t, status, reloaded.Status)
		})
	}
}

func TestStopIdleJob_FailedCancelIsReturnedAndStopStays(t *testing.T) {
	job, cancels := testhelpers.IdleJobWithStatus(t, models.JobStatusInProgress, http.StatusServiceUnavailable)

	err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

	require.Error(t, err)
	assert.EqualValues(t, 1, cancels.Load())
	reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, reloaded.Status)
}

func TestStopIdleJob_ClearsHandleOnlyWhenNoTORCHJobRemains(t *testing.T) {
	tests := []struct {
		name         string
		cancelStatus int
		wantErr      bool
		keepsHandle  bool
	}{
		{"cancel succeeds", http.StatusOK, false, false},
		{"TORCH job is unknown", http.StatusNotFound, false, false},
		// A completed TORCH job also answers 409. Its result must stay available
		// to "pipeline continue".
		{"TORCH job in a final state keeps the handle", http.StatusConflict, false, true},
		{"TORCH job is gone", http.StatusGone, false, false},
		{"cancel fails keeps the handle", http.StatusInternalServerError, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job, _ := testhelpers.IdleJobWithStatus(t, models.JobStatusInProgress, tt.cancelStatus)

			err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

			assert.Equal(t, tt.wantErr, err != nil)
			reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
			require.NoError(t, err)
			assert.Equal(t, models.JobStatusStopped, reloaded.Status)
			if tt.keepsHandle {
				assert.Equal(t, testhelpers.CancelTestTORCHJobID, reloaded.TORCHJobID)
				assert.NotEmpty(t, reloaded.TORCHExtractionURL)
			} else {
				assert.Empty(t, reloaded.TORCHJobID)
				assert.Empty(t, reloaded.TORCHExtractionURL)
			}
		})
	}
}
