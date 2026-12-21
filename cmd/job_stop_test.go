package cmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func stopTestLogger() *lib.Logger { return lib.NewLogger(lib.LogLevelError) }

func TestStopJob_StopsJobWithoutProcess(t *testing.T) {
	jobsDir := persistRunningJob(t)
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, jobStatus(t, jobsDir))
	assert.Contains(t, out.String(), "Job "+watcherTestJobID+" stopped")
	assert.Contains(t, out.String(), "Continue it with: aether pipeline continue aether.yaml "+watcherTestJobID)
}

func TestStopJob_UnknownJobIsAnError(t *testing.T) {
	var out bytes.Buffer

	err := stopJob(t.TempDir(), "aether.yaml", watcherTestJobID, time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.Error(t, err)
	assert.Empty(t, out.String())
}

func TestStopJob_EndedJobIsAnError(t *testing.T) {
	jobsDir := persistRunningJob(t)
	job, err := pipeline.LoadJob(jobsDir, watcherTestJobID)
	require.NoError(t, err)
	require.NoError(t, pipeline.UpdateJob(jobsDir, ptr(models.UpdateJobStatus(*job, models.JobStatusCompleted))))
	var out bytes.Buffer

	err = stopJob(jobsDir, "aether.yaml", watcherTestJobID, time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "is already completed")
	assert.Equal(t, models.JobStatusCompleted, jobStatus(t, jobsDir))
}

func TestStopJob_DoesNotAskAProcessToStopWhenTheLockFailsForAnotherReason(t *testing.T) {
	jobsDir := persistRunningJob(t)
	require.NoError(t, os.Mkdir(filepath.Join(services.GetJobDir(jobsDir, watcherTestJobID), ".lock"), 0o755))
	var out bytes.Buffer
	attempts := 0
	acquire := acquireJobLock
	t.Cleanup(func() { acquireJobLock = acquire })
	acquireJobLock = func(dir, id string, logger *lib.Logger) (*services.JobLock, error) {
		attempts++
		return acquire(dir, id, logger)
	}

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 50*time.Millisecond, 10*time.Millisecond, &out, stopTestLogger())

	require.Error(t, err)
	assert.NotErrorIs(t, err, services.ErrJobLocked)
	assert.Contains(t, err.Error(), "failed to lock job")
	assert.Equal(t, 1, attempts, "a lock failure that is not a lock held by a process must not start the stop request")
	assert.Equal(t, models.JobStatusInProgress, jobStatus(t, jobsDir))
}

func ptr[T any](v T) *T { return &v }

// holdLockUntilStopRequest simulates the process that runs the job. It holds the
// job lock until the stop marker appears, and then runs end and releases the lock.
func holdLockUntilStopRequest(t *testing.T, jobsDir string, end func()) {
	t.Helper()
	holdJobLockUntilStopRequest(t, jobsDir, watcherTestJobID, end)
}

func holdJobLockUntilStopRequest(t *testing.T, jobsDir string, jobID string, end func()) {
	t.Helper()
	lock, err := services.AcquireJobLock(jobsDir, jobID, stopTestLogger())
	require.NoError(t, err)
	testDone := make(chan struct{})
	t.Cleanup(func() { close(testDone) })
	requested := services.NewStopRequestCheck(jobsDir, jobID)
	go func() {
		defer func() { _ = lock.Release() }()
		for !requested() {
			select {
			case <-testDone:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		end()
	}()
}

func stopMarkerExists(jobsDir string) bool {
	_, err := os.Stat(filepath.Join(services.GetJobDir(jobsDir, watcherTestJobID), ".stop"))
	return err == nil
}

func TestStopJob_AsksRunningProcessToStop(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holdLockUntilStopRequest(t, jobsDir, func() {
		_ = pipeline.MarkJobStopped(jobsDir, watcherTestJobID)
	})
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 5*time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.NoError(t, err)
	assert.Contains(t, out.String(), "Job "+watcherTestJobID+" stopped")
	assert.Contains(t, out.String(), "Continue it with: aether pipeline continue aether.yaml "+watcherTestJobID)
	assert.False(t, stopMarkerExists(jobsDir))
}

// The run paths take the job lock, write the state file, and only then start
// the stop request watcher. A request that comes in that gap must stop the job,
// thus the run paths take the stop request check before the lock.
func TestStopJob_StopsProcessWhoseWatcherStartsAfterTheRequest(t *testing.T) {
	jobsDir := persistRunningJob(t)
	requested := services.NewStopRequestCheck(jobsDir, watcherTestJobID)
	lock, err := services.AcquireJobLock(jobsDir, watcherTestJobID, stopTestLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })

	stopped := make(chan error, 1)
	go func() {
		stopped <- stopJob(jobsDir, "aether.yaml", watcherTestJobID, 500*time.Millisecond,
			10*time.Millisecond, io.Discard, stopTestLogger())
	}()
	require.Eventually(t, func() bool { return stopMarkerExists(jobsDir) },
		5*time.Second, time.Millisecond, "job stop did not write its request")

	exits := make(chan int, 1)
	removeWatcher := watchStopRequests(jobsDir, watcherTestJobID, requested, stopTestLogger(),
		5*time.Millisecond, func(code int) {
			exits <- code
			_ = lock.Release()
		})
	defer removeWatcher()

	require.NoError(t, <-stopped)
	assert.Equal(t, 143, <-exits)
	assert.Equal(t, models.JobStatusStopped, jobStatus(t, jobsDir))
}

func TestStopJob_JobThatCompletedWhileStoppingIsAnError(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holdLockUntilStopRequest(t, jobsDir, func() {
		job, err := pipeline.LoadJob(jobsDir, watcherTestJobID)
		if err == nil {
			_ = pipeline.UpdateJob(jobsDir, ptr(models.UpdateJobStatus(*job, models.JobStatusCompleted)))
		}
	})
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 5*time.Second, 10*time.Millisecond, &out, stopTestLogger())

	var ended *pipeline.JobEndedError
	require.ErrorAs(t, err, &ended)
	assert.Contains(t, err.Error(), "is already completed")
	assert.NotContains(t, out.String(), "Continue it with")
	assert.Equal(t, models.JobStatusCompleted, jobStatus(t, jobsDir))
	assert.False(t, stopMarkerExists(jobsDir))
}

func TestStopJob_ProcessThatDoesNotEndIsAnError(t *testing.T) {
	jobsDir := persistRunningJob(t)
	lock, err := services.AcquireJobLock(jobsDir, watcherTestJobID, stopTestLogger())
	require.NoError(t, err)
	defer func() { _ = lock.Release() }()
	var out bytes.Buffer

	err = stopJob(jobsDir, "aether.yaml", watcherTestJobID, 100*time.Millisecond, 10*time.Millisecond, &out, stopTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not end")
	assert.False(t, stopMarkerExists(jobsDir))
	assert.Equal(t, models.JobStatusInProgress, jobStatus(t, jobsDir))
}

func TestStopJob_JobThatFailedWhileStoppingIsAnError(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holdLockUntilStopRequest(t, jobsDir, func() {
		job, err := pipeline.LoadJob(jobsDir, watcherTestJobID)
		if err == nil {
			_ = pipeline.UpdateJob(jobsDir, ptr(models.UpdateJobStatus(*job, models.JobStatusFailed)))
		}
	})
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 5*time.Second, 10*time.Millisecond, &out, stopTestLogger())

	var ended *pipeline.JobEndedError
	require.ErrorAs(t, err, &ended)
	assert.Contains(t, err.Error(), "is already failed")
	assert.NotContains(t, out.String(), "Continue it with")
	assert.Equal(t, models.JobStatusFailed, jobStatus(t, jobsDir))
}

// A process that dies without a record, for example from SIGKILL, leaves the
// job in_progress. The stop then works as if no process held the lock.
func TestStopJob_StopsJobWhoseProcessDiedWithoutRecord(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holdLockUntilStopRequest(t, jobsDir, func() {})
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 5*time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, jobStatus(t, jobsDir))
	assert.Contains(t, out.String(), "Job "+watcherTestJobID+" stopped")
	assert.Contains(t, out.String(), "Continue it with: aether pipeline continue aether.yaml "+watcherTestJobID)
	assert.False(t, stopMarkerExists(jobsDir))
}

// TORCH keeps a cancelled TORCH job and its data, thus the report must tell
// that the cancel does not delete them.
func TestStopJob_ReportsThatCancelDoesNotDeleteTORCHJob(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	job.TORCHJobID = "torch-job-1"
	job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	var out bytes.Buffer

	err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, time.Second, 10*time.Millisecond, &out, logger)

	require.NoError(t, err)
	assert.Contains(t, out.String(),
		"TORCH job torch-job-1 is cancelled. The cancel does not delete it: the TORCH server keeps the TORCH job and its data.\n")
}

func TestStopJob_FailedTORCHCancelKeepsStopAndIsAnError(t *testing.T) {
	var cancels atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancels.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	job.TORCHJobID = "torch-job-1"
	job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	var out bytes.Buffer

	err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, time.Second, 10*time.Millisecond, &out, logger)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "job "+job.JobID+" is stopped, but failed to cancel TORCH job torch-job-1")
	assert.EqualValues(t, 1, cancels.Load())
	stored, loadErr := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
	require.NoError(t, loadErr)
	assert.Equal(t, models.JobStatusStopped, stored.Status)
}

// A TORCH job that is cancelled does not run, thus a handle that the state file
// cannot clear is not an error.
func TestStopJob_FailedHandleClearAfterCancelIsNotAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	job.TORCHJobID = "torch-job-1"
	job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
	job.Status = models.JobStatusStopped
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	failStateWriteOnNth(t, 1)
	var out bytes.Buffer

	err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, time.Second, 10*time.Millisecond, &out, logger)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "Job "+job.JobID+" stopped")
}

// If the stop is not saved, the job is not stopped, thus the error must not
// say that it is.
func TestStopJob_FailedStopSaveDoesNotSayStopped(t *testing.T) {
	jobsDir := persistRunningJob(t)
	failStateWriteOnNth(t, 1)
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, time.Second, 10*time.Millisecond, &out, stopTestLogger())

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "is stopped")
	assert.Contains(t, err.Error(), "failed to stop job "+watcherTestJobID)
}

// After the process records the stop, it can still need time, for example for
// the TORCH cancel. The stop command waits for it beyond its time limit.
func TestStopJob_WaitsForProcessThatRecordedTheStop(t *testing.T) {
	jobsDir := persistRunningJob(t)
	holdLockUntilStopRequest(t, jobsDir, func() {
		_ = pipeline.MarkJobStopped(jobsDir, watcherTestJobID)
		time.Sleep(300 * time.Millisecond)
	})
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", watcherTestJobID, 100*time.Millisecond, 10*time.Millisecond, &out, stopTestLogger())

	require.NoError(t, err)
	assert.Contains(t, out.String(), "Job "+watcherTestJobID+" stopped")
}

// The process records the stop, but its TORCH cancel can fail. The stop command
// then sends the cancel again and reports the result.
func TestStopJob_CancelsTORCHJobAgainAfterTheProcessStopped(t *testing.T) {
	for name, code := range map[string]int{"cancel works": http.StatusOK, "cancel fails": http.StatusServiceUnavailable} {
		t.Run(name, func(t *testing.T) {
			var cancels atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cancels.Add(1)
				w.WriteHeader(code)
			}))
			defer server.Close()
			logger := stopTestLogger()
			job := persistTORCHJob(t, server.URL, logger)
			job.TORCHJobID = "torch-job-1"
			job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
			require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
			holdJobLockUntilStopRequest(t, job.Config.JobsDir, job.JobID, func() {
				_ = pipeline.MarkJobStopped(job.Config.JobsDir, job.JobID)
			})
			var out bytes.Buffer

			err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, 5*time.Second, 10*time.Millisecond, &out, logger)

			assert.EqualValues(t, 1, cancels.Load())
			if code == http.StatusOK {
				require.NoError(t, err)
				assert.Contains(t, out.String(), "Job "+job.JobID+" stopped")
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "failed to cancel TORCH job")
			}
		})
	}
}

// The process cancels the TORCH job and removes its handle. The stop command
// must still tell that the cancel does not delete the TORCH job.
func TestStopJob_ReportsTORCHJobThatTheProcessCancelled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	job.TORCHJobID = "torch-job-1"
	job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	holdJobLockUntilStopRequest(t, job.Config.JobsDir, job.JobID, func() {
		_, _ = pipeline.StopJobAndCancelExtraction(context.Background(), job.Config.JobsDir, job.JobID, logger)
	})
	var out bytes.Buffer

	err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, 5*time.Second, 10*time.Millisecond, &out, logger)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "TORCH job torch-job-1 is cancelled. The cancel does not delete it")
}

// A TORCH job that does not exist, or that is in a final state, was not
// cancelled by aether, thus the report does not name it.
func TestStopJob_NoCancelReportIfTORCHJobWasNotCancelled(t *testing.T) {
	for name, code := range map[string]int{"gone": http.StatusGone, "final state": http.StatusConflict} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			defer server.Close()
			logger := stopTestLogger()
			job := persistTORCHJob(t, server.URL, logger)
			job.TORCHJobID = "torch-job-1"
			job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
			require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
			var out bytes.Buffer

			err := stopJob(job.Config.JobsDir, "aether.yaml", job.JobID, time.Second, 10*time.Millisecond, &out, logger)

			require.NoError(t, err)
			assert.NotContains(t, out.String(), "is cancelled")
		})
	}
}

// A `pipeline continue` that starts during the stop of an idle job must not
// run: its state writes would overwrite the stop.
func TestStopJob_HoldsJobLockWhileItStopsIdleJob(t *testing.T) {
	var lockedDuringCancel atomic.Bool
	var jobsDir, jobID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		locked, err := services.IsJobLocked(jobsDir, jobID)
		require.NoError(t, err)
		lockedDuringCancel.Store(locked)
	}))
	defer server.Close()
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	job.TORCHJobID = "torch-job-1"
	job.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-1"
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	jobsDir, jobID = job.Config.JobsDir, job.JobID
	var out bytes.Buffer

	err := stopJob(jobsDir, "aether.yaml", jobID, time.Second, 10*time.Millisecond, &out, logger)

	require.NoError(t, err)
	assert.True(t, lockedDuringCancel.Load(), "the job lock must be held during the stop")
	locked, err := services.IsJobLocked(jobsDir, jobID)
	require.NoError(t, err)
	assert.False(t, locked, "the stop must release the job lock")
}

func TestJobStopCommand_StopsIdleJobThroughTheCLI(t *testing.T) {
	jobsDir := persistRunningJob(t)
	cfgPath := filepath.Join(t.TempDir(), "aether.yaml")
	cfg := "jobs_dir: " + jobsDir + "\npipeline:\n  enabled_steps:\n    - local_import\n    - dimp\nservices:\n  dimp:\n    url: http://localhost:1\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs([]string{"job", "stop", cfgPath, watcherTestJobID})
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})

	err := rootCmd.Execute()

	require.NoError(t, err)
	assert.Contains(t, out.String(), "Job "+watcherTestJobID+" stopped")
	assert.Contains(t, out.String(), "Continue it with: aether pipeline continue "+cfgPath+" "+watcherTestJobID)
	assert.Equal(t, models.JobStatusStopped, jobStatus(t, jobsDir))
}
