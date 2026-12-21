package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func TestLockAndLoadJob_FailsForMissingJobAndCreatesNothing(t *testing.T) {
	jobsDir := t.TempDir()

	locked, err := lockAndLoadJob(jobsDir, "20260101-000000-000", "run the step", stopTestLogger())

	require.Error(t, err)
	assert.Nil(t, locked)
	assert.NotErrorIs(t, err, services.ErrJobLocked)
	assert.NotContains(t, err.Error(), "Another process")
	entries, readErr := os.ReadDir(jobsDir)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestLockAndLoadJob_NamesAnotherProcessOnlyForALockedJob(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holder, err := services.AcquireJobLock(jobsDir, watcherTestJobID, stopTestLogger())
	require.NoError(t, err)
	defer releaseJobLock(holder, stopTestLogger())

	locked, err := lockAndLoadJob(jobsDir, watcherTestJobID, "run the step", stopTestLogger())

	require.Error(t, err)
	assert.Nil(t, locked)
	assert.ErrorIs(t, err, services.ErrJobLocked)
	assert.Contains(t, err.Error(), "cannot run the step")
	assert.Contains(t, err.Error(), "Another process may be working on this job")
}

func TestLockAndLoadJob_LoadsTheJobUnderTheLock(t *testing.T) {
	jobsDir := persistRunningJob(t)

	locked, err := lockAndLoadJob(jobsDir, watcherTestJobID, "run the step", stopTestLogger())

	require.NoError(t, err)
	defer locked.release(stopTestLogger())
	assert.Equal(t, watcherTestJobID, locked.job.JobID)
	assert.Equal(t, models.JobStatusInProgress, locked.job.Status)
	isLocked, err := services.IsJobLocked(jobsDir, watcherTestJobID)
	require.NoError(t, err)
	assert.True(t, isLocked)
}

func TestLockAndLoadJob_ReleasesTheLockWhenTheJobDoesNotLoad(t *testing.T) {
	jobsDir := persistRunningJob(t)
	require.NoError(t, os.WriteFile(filepath.Join(services.GetJobDir(jobsDir, watcherTestJobID), services.StateFileName), []byte("{"), 0o644))

	locked, err := lockAndLoadJob(jobsDir, watcherTestJobID, "run the step", stopTestLogger())

	require.Error(t, err)
	assert.Nil(t, locked)
	assert.Contains(t, err.Error(), "failed to load job")
	isLocked, lockErr := services.IsJobLocked(jobsDir, watcherTestJobID)
	require.NoError(t, lockErr)
	assert.False(t, isLocked)
}

func TestLockAndLoadJob_IgnoresAStopRequestThatExistedBeforeTheLock(t *testing.T) {
	jobsDir := persistRunningJob(t)
	require.NoError(t, services.RequestStop(jobsDir, watcherTestJobID))

	locked, err := lockAndLoadJob(jobsDir, watcherTestJobID, "run the step", stopTestLogger())

	require.NoError(t, err)
	defer locked.release(stopTestLogger())
	assert.False(t, locked.stopRequested())
}

func TestLockError_HintsAtAnotherProcessOnlyForALockedJob(t *testing.T) {
	other := lockError("send", os.ErrPermission)
	held := lockError("send", fmt.Errorf("job x is locked by another process: %w", services.ErrJobLocked))

	assert.NotContains(t, other.Error(), "Another process")
	assert.ErrorIs(t, other, os.ErrPermission)
	assert.Contains(t, held.Error(), "Another process may be working on this job")
}
