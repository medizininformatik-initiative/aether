package integration

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestStopIdleJob_ConflictMarksTORCHJobAsEnded(t *testing.T) {
	job, cancels := testhelpers.IdleJobWithStatus(t, models.JobStatusInProgress, http.StatusConflict)
	jobsDir := job.Config.JobsDir

	require.NoError(t, pipeline.StopIdleJob(context.Background(), jobsDir, job.JobID, testhelpers.SeamLogger()))

	running, err := pipeline.RunningTORCHJobID(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Empty(t, running)
	unattended, err := pipeline.UnattendedExtractions(jobsDir)
	require.NoError(t, err)
	assert.Empty(t, unattended)

	require.NoError(t, pipeline.StopIdleJob(context.Background(), jobsDir, job.JobID, testhelpers.SeamLogger()))
	assert.EqualValues(t, 1, cancels.Load())
}

// A TORCH server or a proxy without the $cancel route answers 404, but the
// status URL tells that the TORCH job still runs.
func TestStopIdleJob_NotFoundCancelKeepsHandleIfTORCHJobStillRuns(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/fhir/__status/"+testhelpers.CancelTestTORCHJobID {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)
	jobsDir := job.Config.JobsDir

	err := pipeline.StopIdleJob(context.Background(), jobsDir, job.JobID, testhelpers.SeamLogger())

	require.Error(t, err)
	running, err := pipeline.RunningTORCHJobID(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, testhelpers.CancelTestTORCHJobID, running)
}

func TestStopJobAndCancelExtraction_CancelledTORCHJobDoesNotRunIfHandleStays(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(server.Close)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)
	testhelpers.FailSaveOnNth(t, 2) // the stop is the first save, the removal of the handle the second

	var logs bytes.Buffer

	running, err := pipeline.StopJobAndCancelExtraction(context.Background(), job.Config.JobsDir, job.JobID, lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs))

	require.NoError(t, err)
	assert.Empty(t, running)
	assert.Contains(t, logs.String(), "its handle stays in the job state")
}

func TestStopJobAndCancelExtraction_WarnsIfEndedTORCHJobIsNotRecorded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)
	testhelpers.FailSaveOnNth(t, 2) // the stop is the first save, the record of the ended TORCH job the second
	var logs bytes.Buffer

	running, err := pipeline.StopJobAndCancelExtraction(context.Background(), job.Config.JobsDir, job.JobID, lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs))

	require.NoError(t, err)
	assert.Empty(t, running)
	assert.Contains(t, logs.String(), "the job state does not record it")
}

// If the status URL cannot be read, aether cannot know if the TORCH job exists,
// thus the handle stays.
func TestStopIdleJob_NotFoundCancelKeepsHandleIfStatusIsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)
	unreachable := httptest.NewServer(http.NotFoundHandler())
	unreachable.Close()
	job.TORCHExtractionURL = unreachable.URL + "/fhir/__status/" + testhelpers.CancelTestTORCHJobID
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	var logs bytes.Buffer

	err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs))

	require.Error(t, err)
	running, err := pipeline.RunningTORCHJobID(job.Config.JobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, testhelpers.CancelTestTORCHJobID, running)
	assert.Contains(t, logs.String(), "Could not check if the TORCH job exists")
}

func TestStopIdleJob_EndedMarkDoesNotHideALaterTORCHJob(t *testing.T) {
	var mu sync.Mutex
	var cancelPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cancelPaths = append(cancelPaths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)
	jobsDir := job.Config.JobsDir
	require.NoError(t, pipeline.StopIdleJob(context.Background(), jobsDir, job.JobID, testhelpers.SeamLogger()))

	pipeline.ResetStoppedJobsForTesting()
	resubmitted, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err)
	resubmitted.Status = models.JobStatusInProgress
	resubmitted.TORCHJobID = "torch-job-8"
	resubmitted.TORCHExtractionURL = server.URL + "/fhir/__status/torch-job-8"
	require.NoError(t, pipeline.UpdateJob(jobsDir, resubmitted))

	running, err := pipeline.RunningTORCHJobID(jobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, "torch-job-8", running)
	require.NoError(t, pipeline.StopIdleJob(context.Background(), jobsDir, job.JobID, testhelpers.SeamLogger()))
	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, cancelPaths, "/fhir/Task/torch-job-8/$cancel")
}

// conflictServer answers the cancel with 409 and the Task with the TORCH job
// status taskStatus.
func conflictServer(t *testing.T, taskStatus string) *httptest.Server {
	t.Helper()
	return conflictServerWithCodings(t, fmt.Sprintf(`{"system":"https://medizininformatik-initiative.de/torch/job-status","code":%q}`, taskStatus))
}

// conflictServerWithCodings answers the cancel with 409 and the Task with the
// businessStatus codings.
func conflictServerWithCodings(t *testing.T, codings string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/fhir/Task/"+testhelpers.CancelTestTORCHJobID {
			w.Header().Set("Content-Type", "application/fhir+json")
			_, _ = fmt.Fprintf(w, `{"resourceType":"Task","businessStatus":{"coding":[%s]}}`, codings)
			return
		}
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	return server
}

// A failed or deleted TORCH job has no result, thus the handle goes and
// `pipeline continue` submits a new TORCH job.
func TestStopIdleJob_ConflictRemovesHandleOfTORCHJobWithoutResult(t *testing.T) {
	for _, taskStatus := range []string{"FAILED", "DELETED"} {
		t.Run(taskStatus, func(t *testing.T) {
			job := testhelpers.PersistTORCHExtractionJob(t, conflictServer(t, taskStatus).URL)

			err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

			require.NoError(t, err)
			reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
			require.NoError(t, err)
			assert.Empty(t, reloaded.TORCHJobID)
			assert.Empty(t, reloaded.TORCHExtractionURL)
			assert.Empty(t, reloaded.CancelledTORCHJobID)
		})
	}
}

// A completed TORCH job keeps its result, thus the handle stays and
// `pipeline continue` gets the result. Only the coding of the TORCH job status
// system counts.
func TestStopIdleJob_ConflictKeepsHandleOfCompletedTORCHJob(t *testing.T) {
	server := conflictServerWithCodings(t,
		`{"system":"http://example.org/other","code":"FAILED"},{"system":"https://medizininformatik-initiative.de/torch/job-status","code":"COMPLETED"}`)
	job := testhelpers.PersistTORCHExtractionJob(t, server.URL)

	err := pipeline.StopIdleJob(context.Background(), job.Config.JobsDir, job.JobID, testhelpers.SeamLogger())

	require.NoError(t, err)
	reloaded, err := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, testhelpers.CancelTestTORCHJobID, reloaded.TORCHJobID)
	assert.Equal(t, testhelpers.CancelTestTORCHJobID, reloaded.EndedTORCHJobID)
}

func TestStopJobAndCancelExtraction_WarnsIfHandleOfTORCHJobWithoutResultStays(t *testing.T) {
	job := testhelpers.PersistTORCHExtractionJob(t, conflictServer(t, "FAILED").URL)
	testhelpers.FailSaveOnNth(t, 2) // the stop is the first save, the removal of the handle the second
	var logs bytes.Buffer

	_, err := pipeline.StopJobAndCancelExtraction(context.Background(), job.Config.JobsDir, job.JobID, lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs))

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "TORCH job ended without a result, but its handle stays in the job state")
}
