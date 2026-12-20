package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	"github.com/medizininformatik-initiative/aether/internal/testsupport/mocktorch"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// countingTORCH wraps a mock TORCH whose extraction does not end, and counts the
// extraction submits.
func countingTORCH(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	submits := &atomic.Int32{}
	mock := mocktorch.New(mocktorch.Config{CohortSize: 10, BatchSize: 1, PollsPerBatch: 1_000_000}).Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/fhir/$extract-data" {
			submits.Add(1)
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server, submits
}

func torchStatusCode(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// runTORCHStepInBackground runs the torch step, as the job process does, and
// returns the channel with the result of the step.
func runTORCHStepInBackground(job *models.PipelineJob, logger *lib.Logger) <-chan error {
	result := make(chan error, 1)
	go func() {
		httpClient := services.NewHTTPClient(2*time.Second, job.Config.Retry, models.TLSConfig{}, logger)
		result <- pipeline.RunStep(models.StepTorchImport, &pipeline.StepContext{
			Job:        job,
			Layout:     services.NewJobLayout(job.Config.JobsDir, job.JobID, job.Config.Pipeline.EnabledSteps),
			Logger:     logger,
			HTTPClient: httpClient,
		})
	}()
	return result
}

func persistTORCHJob(t *testing.T, torchURL string, logger *lib.Logger) *models.PipelineJob {
	t.Helper()
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o755))
	crtdlPath := filepath.Join(tempDir, "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath,
		[]byte(`{"cohortDefinition":{"version":"1.0.0","inclusionCriteria":[]},"dataExtraction":{"attributeGroups":[]}}`), 0o644))
	config := models.ProjectConfig{
		Services: models.ServiceConfig{TORCH: models.TORCHConfig{
			BaseURL:            torchURL,
			ExtractionTimeout:  time.Minute,
			PollingInterval:    10 * time.Millisecond,
			MaxPollingInterval: 10 * time.Millisecond,
		}},
		Pipeline: models.PipelineConfig{EnabledSteps: []models.StepName{models.StepTorchImport}},
		Retry:    models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1},
		JobsDir:  jobsDir,
	}
	job, err := pipeline.CreateJob(models.GenerateJobID(), "", crtdlPath, config, logger)
	require.NoError(t, err)
	job = pipeline.StartJob(job)
	job.Steps[0] = testhelpers.MustStartStep(t, job.Steps[0])
	require.NoError(t, pipeline.UpdateJob(jobsDir, job))
	return job
}

// TestStopRequestWatcher_RemoveWaitsForStopThatCameDuringSubmit stops the job
// while the TORCH submit is in progress. The step then ends with ErrJobStopped
// before the watcher has cancelled the new TORCH job. The run path removes the
// watcher next, and the process must not end before the cancel.
func TestStopRequestWatcher_RemoveWaitsForStopThatCameDuringSubmit(t *testing.T) {
	mock := mocktorch.New(mocktorch.Config{CohortSize: 10, BatchSize: 1, PollsPerBatch: 1_000_000}).Handler()
	submitStarted := make(chan struct{})
	releaseSubmit := make(chan struct{})
	cancels := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/fhir/$extract-data":
			close(submitStarted)
			<-releaseSubmit
		case strings.HasSuffix(r.URL.Path, "/$cancel"):
			time.Sleep(300 * time.Millisecond)
			cancels.Add(1)
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	jobsDir := job.Config.JobsDir

	exited := make(chan int, 1)
	removeWatcher := watchStopRequests(jobsDir, job.JobID, services.NewStopRequestCheck(jobsDir, job.JobID), logger, 10*time.Millisecond,
		func(code int) { exited <- code })
	stepResult := runTORCHStepInBackground(job, logger)
	select {
	case <-submitStarted:
	case err := <-stepResult:
		t.Fatalf("the step ended before its submit reached TORCH: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the submit did not reach TORCH")
	}
	require.NoError(t, services.RequestStop(jobsDir, job.JobID))
	require.Eventually(t, func() bool { return stopRecorded(jobsDir, job.JobID) },
		5*time.Second, 5*time.Millisecond, "stop recorded")
	close(releaseSubmit)
	require.ErrorIs(t, <-stepResult, pipeline.ErrJobStopped)

	removeWatcher()

	select {
	case code := <-exited:
		assert.Equal(t, 143, code)
	default:
		t.Fatal("the watcher was removed before it ended the process")
	}
	assert.EqualValues(t, 1, cancels.Load(), "the new TORCH job must be cancelled")
}

// The report names only a TORCH job that this stop cancelled. A new submit
// replaces the TORCH job of an earlier cancel.
func TestStopJob_DoesNotReportEarlierCancelledTORCHJob(t *testing.T) {
	mock := mocktorch.New(mocktorch.Config{CohortSize: 10, BatchSize: 1, PollsPerBatch: 1_000_000}).Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/$cancel") {
			w.WriteHeader(http.StatusConflict)
			return
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	jobsDir := job.Config.JobsDir
	job.CancelledTORCHJobID = "torch-job-A"
	require.NoError(t, pipeline.UpdateJob(jobsDir, job))

	lock, err := services.AcquireJobLock(jobsDir, job.JobID, logger)
	require.NoError(t, err)
	exited := make(chan int, 1)
	stopWatcher := watchStopRequests(jobsDir, job.JobID, services.NewStopRequestCheck(jobsDir, job.JobID), logger, 10*time.Millisecond,
		func(code int) {
			_ = lock.Release()
			exited <- code
		})
	defer stopWatcher()
	// TORCH answers the cancel with 409, thus the step polls on until the test ends.
	_ = runTORCHStepInBackground(job, logger)
	require.Eventually(t, func() bool {
		current, err := pipeline.LoadJob(jobsDir, job.JobID)
		return err == nil && current.TORCHJobID != ""
	}, 5*time.Second, 5*time.Millisecond, "extraction")
	var out bytes.Buffer

	require.NoError(t, stopJob(jobsDir, "aether.yaml", job.JobID, 5*time.Second, 10*time.Millisecond, &out, logger))

	assert.Equal(t, 143, <-exited)
	assert.NotContains(t, out.String(), "torch-job-A")
}

// TestStopJob_CancelsTORCHJobAndContinueSubmitsNewExtraction runs the torch step
// against a TORCH job that does not end, stops the job from "another process",
// and continues it.
func TestStopJob_CancelsTORCHJobAndContinueSubmitsNewExtraction(t *testing.T) {
	server, submits := countingTORCH(t)
	logger := stopTestLogger()
	job := persistTORCHJob(t, server.URL, logger)
	jobsDir := job.Config.JobsDir

	lock, err := services.AcquireJobLock(jobsDir, job.JobID, logger)
	require.NoError(t, err)
	exited := make(chan int, 1)
	stopWatcher := watchStopRequests(jobsDir, job.JobID, services.NewStopRequestCheck(jobsDir, job.JobID), logger, 10*time.Millisecond,
		func(code int) {
			_ = lock.Release()
			exited <- code
		})
	defer stopWatcher()
	stepResult := runTORCHStepInBackground(job, logger)
	require.Eventually(t, func() bool {
		current, err := pipeline.LoadJob(jobsDir, job.JobID)
		return err == nil && current.TORCHJobID != ""
	}, 5*time.Second, 5*time.Millisecond, "first extraction")
	current, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	statusURL := current.TORCHExtractionURL
	require.Equal(t, http.StatusAccepted, torchStatusCode(t, statusURL))

	var out bytes.Buffer
	require.NoError(t, stopJob(jobsDir, "aether.yaml", job.JobID, 5*time.Second, 10*time.Millisecond, &out, logger))

	assert.Equal(t, 143, <-exited)
	assert.Contains(t, out.String(), "Job "+job.JobID+" stopped")
	assert.Equal(t, http.StatusGone, torchStatusCode(t, statusURL), "TORCH job must be cancelled")
	stopped, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, stopped.Status)
	assert.Empty(t, stopped.TORCHJobID, "the cancelled TORCH job must leave no handle")
	require.ErrorIs(t, <-stepResult, pipeline.ErrJobStopped)
	assert.EqualValues(t, 1, submits.Load(), "the stopped process must not submit again")

	pipeline.ResetStoppedJobsForTesting()
	resumed, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	resumedLock, err := services.AcquireJobLock(jobsDir, job.JobID, logger)
	require.NoError(t, err)
	resumedExited := make(chan int, 1)
	resumedWatcher := watchStopRequests(jobsDir, job.JobID, services.NewStopRequestCheck(jobsDir, job.JobID), logger, 10*time.Millisecond,
		func(code int) {
			_ = resumedLock.Release()
			resumedExited <- code
		})
	defer resumedWatcher()
	resumedResult := runTORCHStepInBackground(resumed, logger)
	var newStatusURL string
	require.Eventually(t, func() bool {
		current, err := pipeline.LoadJob(jobsDir, job.JobID)
		if err != nil || current.TORCHJobID == "" || current.TORCHExtractionURL == statusURL {
			return false
		}
		newStatusURL = current.TORCHExtractionURL
		return true
	}, 5*time.Second, 5*time.Millisecond, "new extraction")
	require.Equal(t, http.StatusAccepted, torchStatusCode(t, newStatusURL))

	out.Reset()
	require.NoError(t, stopJob(jobsDir, "aether.yaml", job.JobID, 5*time.Second, 10*time.Millisecond, &out, logger))

	assert.Equal(t, 143, <-resumedExited)
	assert.Equal(t, http.StatusGone, torchStatusCode(t, newStatusURL), "the new TORCH job must be cancelled")
	stoppedAgain, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusStopped, stoppedAgain.Status)
	assert.Empty(t, stoppedAgain.TORCHJobID, "the cancelled new TORCH job must leave no handle")
	select {
	case err := <-resumedResult:
		require.ErrorIs(t, err, pipeline.ErrJobStopped)
	case <-time.After(10 * time.Second):
		t.Fatal("the resumed step did not end after the stop")
	}
	assert.EqualValues(t, 2, submits.Load(), "the stopped process must not submit again")
}
