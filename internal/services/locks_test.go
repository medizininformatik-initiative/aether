package services

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

func testLockLogger() *lib.Logger {
	return lib.NewLogger(lib.LogLevelError)
}

func TestAcquireJobLockCreatesLockFileAndReportsLocked(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-acquire"

	locked, err := IsJobLocked(jobsDir, jobID)
	require.NoError(t, err)
	assert.False(t, locked, "job should not be locked before acquire")

	mustCreateJobDir(t, jobsDir, jobID)
	lock, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)
	require.NotNil(t, lock)

	lockPath := filepath.Join(GetJobDir(jobsDir, jobID), ".lock")
	content, err := os.ReadFile(lockPath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "pid=")
	assert.True(t, strings.Contains(string(content), "time="), "lock file should record acquisition time")

	locked, err = IsJobLocked(jobsDir, jobID)
	require.NoError(t, err)
	assert.True(t, locked, "job should report locked while held")

	require.NoError(t, lock.Release())
	locked, err = IsJobLocked(jobsDir, jobID)
	require.NoError(t, err)
	assert.False(t, locked, "job should report unlocked after release")
}

func TestAcquireJobLockFailsWhenAlreadyHeld(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-contended"

	mustCreateJobDir(t, jobsDir, jobID)
	first, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)
	defer func() { _ = first.Release() }()

	second, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	assert.Nil(t, second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "locked by another process")
}

func TestAcquireJobLockWaitsForShortlyHeldLock(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-short-hold"

	mustCreateJobDir(t, jobsDir, jobID)
	holder, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)

	// The hold is much shorter than lockRetries*lockRetryInterval, but longer
	// than one retry interval.
	go func() {
		time.Sleep(5 * lockRetryInterval)
		_ = holder.Release()
	}()

	lock, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)
	require.NoError(t, lock.Release())
}

func TestWithJobLockPropagatesErrorAndReleases(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-with-lock"

	wantErr := errors.New("callback failed")
	mustCreateJobDir(t, jobsDir, jobID)
	err := WithJobLock(jobsDir, jobID, testLockLogger(), func() error {
		locked, err := IsJobLocked(jobsDir, jobID)
		require.NoError(t, err)
		assert.True(t, locked, "lock should be held during callback")
		return wantErr
	})
	require.ErrorIs(t, err, wantErr)

	locked, err := IsJobLocked(jobsDir, jobID)
	require.NoError(t, err)
	assert.False(t, locked, "lock should be released after WithJobLock returns")

	// A follow-up acquire must succeed, proving the lock was released.
	lock, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)
	require.NoError(t, lock.Release())
}

func TestAcquireAndReleaseLogNoWarnings(t *testing.T) {
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs)

	jobsDir := t.TempDir()
	mustCreateJobDir(t, jobsDir, "job-quiet")
	lock, err := AcquireJobLock(jobsDir, "job-quiet", logger)
	require.NoError(t, err)
	require.NoError(t, lock.Release())

	assert.Empty(t, logs.String())
}

func TestWithJobLockLogsNoErrorOnCleanRelease(t *testing.T) {
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs)

	jobsDir := t.TempDir()
	mustCreateJobDir(t, jobsDir, "job-quiet")
	err := WithJobLock(jobsDir, "job-quiet", logger, func() error { return nil })
	require.NoError(t, err)

	assert.Empty(t, logs.String())
}

func TestReleaseIsIdempotent(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-double-release"

	mustCreateJobDir(t, jobsDir, jobID)
	lock, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)

	require.NoError(t, lock.Release())
	assert.NotPanics(t, func() {
		require.NoError(t, lock.Release())
	})
}

func TestAcquireJobLockFailsForMissingJobAndCreatesNothing(t *testing.T) {
	jobsDir := t.TempDir()

	lock, err := AcquireJobLock(jobsDir, "job-missing", testLockLogger())

	require.Error(t, err)
	assert.Nil(t, lock)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.NotErrorIs(t, err, ErrJobLocked)
	entries, readErr := os.ReadDir(jobsDir)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestAcquireJobLockReturnsErrJobLockedWhileAnotherLockIsHeld(t *testing.T) {
	jobsDir := t.TempDir()
	jobID := "job-held"
	require.NoError(t, os.MkdirAll(GetJobDir(jobsDir, jobID), 0o755))
	mustCreateJobDir(t, jobsDir, jobID)
	first, err := AcquireJobLock(jobsDir, jobID, testLockLogger())
	require.NoError(t, err)
	defer func() { _ = first.Release() }()

	second, err := AcquireJobLock(jobsDir, jobID, testLockLogger())

	require.Error(t, err)
	assert.Nil(t, second)
	assert.ErrorIs(t, err, ErrJobLocked)
	assert.Contains(t, err.Error(), jobID)
}

func mustCreateJobDir(t *testing.T, jobsDir string, jobID string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(GetJobDir(jobsDir, jobID), 0o755))
}
