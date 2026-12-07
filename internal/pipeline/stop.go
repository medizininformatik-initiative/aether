package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// A stop and the run loop write one state file from two goroutines.
// stopMu makes each read-modify-write of the job status atomic, and stoppedJobs
// holds the jobs that reached their final state.
//
// After a stop writes `stopped`, the process is about to end. A step that
// finishes at that moment must not put the job back to in_progress, and it must
// not overwrite the stop with a snapshot it read before the stop. Thus every
// later write to that job is dropped.
//
// submits holds the TORCH submits in progress. The state file has no handle
// for such a submit yet, thus a stop takes the TORCH job ID from the channel.
var (
	stopMu      sync.Mutex
	stoppedJobs = map[string]bool{}
	submits     = map[string]chan string{}
)

// TORCHCancelTimeout limits the $cancel request to TORCH, together with the
// read of the status URL after a 404. A stop must end soon, also if the TORCH
// server does not answer.
const TORCHCancelTimeout = 5 * time.Second

// ErrJobStopped tells that a step did not start work on TORCH, because the user
// stopped the job.
var ErrJobStopped = errors.New("job is stopped")

// MarkJobStopped records that the user stopped the job process.
//
// It re-reads the state file instead of using the in-memory job, because the run
// loop owns that value and keeps writing to it. Only an in_progress job changes:
// a signal that arrives after the loop settled the job must not overwrite the
// real outcome.
func MarkJobStopped(jobsDir string, jobID string) error {
	stopMu.Lock()
	defer stopMu.Unlock()

	job, err := LoadJob(jobsDir, jobID)
	if err != nil {
		return fmt.Errorf("failed to load job to stop it: %w", err)
	}
	if job.Status != models.JobStatusInProgress {
		return nil
	}
	_, err = recordStop(jobsDir, job)
	return err
}

// markRunningJobStopped records the stop of a job that a process runs. Unlike
// MarkJobStopped, it stops a job in any state that is not ended, because a
// process that runs a step of such a job (for example `job run --step`) is about
// to end. It returns the job as it was before the stop, and the channel of a
// TORCH submit in progress, or nil.
func markRunningJobStopped(jobsDir string, jobID string) (*models.PipelineJob, <-chan string, error) {
	stopMu.Lock()
	defer stopMu.Unlock()

	job, err := LoadJob(jobsDir, jobID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load job to stop it: %w", err)
	}
	if job.Status.IsEnded() {
		return nil, nil, &JobEndedError{JobID: jobID, Status: job.Status}
	}
	submitted, err := recordStop(jobsDir, job)
	if err != nil {
		return nil, nil, err
	}
	return job, submitted, nil
}

// recordStop writes the status `stopped`, and drops every later write to the
// job. The caller must hold stopMu. It returns the channel of a TORCH submit in
// progress, or nil.
func recordStop(jobsDir string, job *models.PipelineJob) (<-chan string, error) {
	if err := saveStopped(jobsDir, job); err != nil {
		return nil, err
	}
	key := stopKey(jobsDir, job.JobID)
	stoppedJobs[key] = true
	return submits[key], nil
}

// beginSubmit registers a TORCH submit for the job, or returns ErrJobStopped.
// The caller must call the returned function with the new TORCH job ID, or
// with "" if the submit failed, after it persisted the handle.
func beginSubmit(jobsDir string, jobID string) (func(torchJobID string), error) {
	stopMu.Lock()
	defer stopMu.Unlock()

	if isStopped(jobsDir, jobID) {
		return nil, ErrJobStopped
	}
	key := stopKey(jobsDir, jobID)
	ch := make(chan string, 1)
	submits[key] = ch
	return func(torchJobID string) {
		stopMu.Lock()
		delete(submits, key)
		stopMu.Unlock()
		ch <- torchJobID
		close(ch)
	}, nil
}

// persistSubmittedHandle writes the TORCH job handle of a new submit. If a stop
// is recorded, UpdateJob would write nothing. Then this function adds only the
// handle to the stopped state, so that `pipeline continue` finds the TORCH job
// when the cancel fails.
func persistSubmittedHandle(jobsDir string, job *models.PipelineJob) error {
	stopMu.Lock()
	defer stopMu.Unlock()

	if !isStopped(jobsDir, job.JobID) {
		return saveJob(jobsDir, job)
	}
	return updateStoredHandle(jobsDir, job.JobID, func(stored *models.PipelineJob) bool {
		stored.TORCHJobID = job.TORCHJobID
		stored.TORCHExtractionURL = job.TORCHExtractionURL
		stored.CancelledTORCHJobID = job.CancelledTORCHJobID
		return true
	})
}

// updateStoredHandle changes the TORCH handle in the state file of a job. It
// writes directly, because UpdateJob drops writes after a stop. change returns
// false if the handle must stay as it is. The caller must hold stopMu.
func updateStoredHandle(jobsDir string, jobID string, change func(stored *models.PipelineJob) bool) error {
	stored, err := LoadJob(jobsDir, jobID)
	if err != nil {
		return fmt.Errorf("failed to load stopped job: %w", err)
	}
	if !change(stored) {
		return nil
	}
	return saveJob(jobsDir, stored)
}

// StopJobAndCancelExtraction records the stop of a job that a process runs, and
// then cancels the TORCH job that the torch step waits for. After a cancel that
// leaves no TORCH job, the handle is removed from the state file, and `pipeline
// continue` submits a new extraction. If the cancel fails, the handle stays.
//
// The stop comes first: the run loop of this process also gets 410 Gone after
// the cancel, and it must not submit a new extraction. If a submit is in
// progress, the stop waits for it and cancels the new TORCH job. Only the
// cancel request has a time limit, TORCHCancelTimeout.
//
// It returns the ID of the TORCH job that still runs after the stop, or "".
// It returns *JobEndedError if the job is completed or failed.
func StopJobAndCancelExtraction(ctx context.Context, jobsDir string, jobID string, logger *lib.Logger) (string, error) {
	job, submitted, err := markRunningJobStopped(jobsDir, jobID)
	if err != nil {
		return "", err
	}

	torchJobID := torchJobToCancel(job, submitted)
	if torchJobID == "" {
		return "", nil
	}
	if err := cancelTORCHJob(ctx, jobsDir, job, torchJobID, logger); err != nil {
		return torchJobID, err
	}
	return "", nil
}

// torchJobToCancel returns the ID of the TORCH job to cancel, or "" if there is
// none. A submit in progress has priority over the handle in the state file.
//
// The wait for a submit has no deadline of its own: the submit ends by the
// timeout and the retries of its TORCH request. If the process ended earlier,
// the new TORCH job would run without a collector.
func torchJobToCancel(job *models.PipelineJob, submitted <-chan string) string {
	if submitted != nil {
		return <-submitted
	}
	return runningTORCHJobID(job)
}

// JobEndedError tells that a job cannot stop, because it is completed or failed.
type JobEndedError struct {
	JobID  string
	Status models.JobStatus
}

func (e *JobEndedError) Error() string {
	return fmt.Sprintf("job %s is already %s", e.JobID, e.Status)
}

// StopIdleJob stops a job that no process runs. It persists the status
// `stopped` and cancels the TORCH job that the torch step waits for. A job that
// is already stopped stays stopped, and its TORCH job is cancelled again, because
// the first cancel can have failed.
//
// If the cancel fails, the status `stopped` stays in the state file.
func StopIdleJob(ctx context.Context, jobsDir string, jobID string, logger *lib.Logger) error {
	job, err := stopIdleJobState(jobsDir, jobID)
	if err != nil {
		return err
	}
	torchJobID := runningTORCHJobID(job)
	if torchJobID == "" {
		return nil
	}
	return cancelTORCHJob(ctx, jobsDir, job, torchJobID, logger)
}

func stopIdleJobState(jobsDir string, jobID string) (*models.PipelineJob, error) {
	stopMu.Lock()
	defer stopMu.Unlock()

	job, err := LoadJob(jobsDir, jobID)
	if err != nil {
		return nil, fmt.Errorf("failed to load job to stop it: %w", err)
	}
	if job.Status.IsEnded() {
		return nil, &JobEndedError{JobID: jobID, Status: job.Status}
	}
	if job.Status == models.JobStatusStopped {
		return job, nil
	}

	if err := saveStopped(jobsDir, job); err != nil {
		return nil, err
	}
	return job, nil
}

func saveStopped(jobsDir string, job *models.PipelineJob) error {
	update := models.UpdateJobStatus(*job, models.JobStatusStopped)
	if err := saveJob(jobsDir, &update); err != nil {
		return fmt.Errorf("failed to save stopped job state: %w", err)
	}
	return nil
}

// cancelTORCHJob sends the cancel request. If no TORCH job remains afterwards,
// it removes the handle from the state file. A handle that it cannot remove
// gives only a log warning, because the TORCH job does not run. The same
// applies to a TORCH job in a final state that the state file cannot record.
// It returns *TORCHCancelError if the cancel fails. If the TORCH job already ended
// (409) and did not fail and was not deleted, the handle stays, so that
// `pipeline continue` re-attaches and gets a completed result. If the cancel fails, the handle stays, so that the user can
// see the job and cancel again.
func cancelTORCHJob(ctx context.Context, jobsDir string, job *models.PipelineJob, torchJobID string, logger *lib.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, TORCHCancelTimeout)
	defer cancel()
	logger.Info("Cancelling TORCH job", "torch_job_id", torchJobID)
	torchConfig := job.Config.Services.TORCH
	httpClient := services.NewHTTPClient(torchConfig.EffectiveRequestTimeout(), job.Config.Retry, job.Config.TLS, logger)
	client := services.NewTORCHClient(torchConfig, httpClient, logger)
	err := client.CancelExtraction(ctx, torchJobID)
	if err == nil || torchJobGone(ctx, client, jobsDir, job.JobID, torchJobID, err, logger) {
		if err := clearTORCHHandle(jobsDir, job.JobID, torchJobID, err == nil); err != nil {
			logger.Warn("TORCH job is cancelled, but its handle stays in the job state", "torch_job_id", torchJobID, "error", err)
		}
		return nil
	}
	if torchStatus(err) == http.StatusConflict && torchJobWithoutResult(ctx, client, torchJobID, logger) {
		logger.Info("TORCH job ended without a result; pipeline continue submits a new TORCH job", "torch_job_id", torchJobID)
		if err := clearTORCHHandle(jobsDir, job.JobID, torchJobID, false); err != nil {
			logger.Warn("TORCH job ended without a result, but its handle stays in the job state", "torch_job_id", torchJobID, "error", err)
		}
		return nil
	}
	if torchStatus(err) == http.StatusConflict {
		logger.Info("TORCH job already ended; pipeline continue re-attaches to it", "torch_job_id", torchJobID)
		if err := markTORCHJobEnded(jobsDir, job.JobID, torchJobID); err != nil {
			logger.Warn("TORCH job already ended, but the job state does not record it", "torch_job_id", torchJobID, "error", err)
		}
		return nil
	}
	return &TORCHCancelError{TORCHJobID: torchJobID, Err: err}
}

// TORCHCancelError tells that the cancel of the TORCH job failed. The stop of
// the job is already recorded.
type TORCHCancelError struct {
	TORCHJobID string
	Err        error
}

func (e *TORCHCancelError) Error() string {
	return fmt.Sprintf("failed to cancel TORCH job %s: %v", e.TORCHJobID, e.Err)
}

func (e *TORCHCancelError) Unwrap() error {
	return e.Err
}

// clearTORCHHandle removes the handle of the cancelled TORCH job from the state
// file. It leaves a handle for another TORCH job alone. If cancelled is true,
// the TORCH job still exists on the TORCH server, thus the state file records
// its ID.
func clearTORCHHandle(jobsDir string, jobID string, torchJobID string, cancelled bool) error {
	stopMu.Lock()
	defer stopMu.Unlock()

	return updateStoredHandle(jobsDir, jobID, func(stored *models.PipelineJob) bool {
		if stored.TORCHJobID != torchJobID {
			return false
		}
		stored.TORCHJobID = ""
		stored.TORCHExtractionURL = ""
		if cancelled {
			stored.CancelledTORCHJobID = torchJobID
		}
		return true
	})
}

// markTORCHJobEnded records that the TORCH job is in a final state. The handle
// stays, so that `pipeline continue` gets the result. The record names the
// TORCH job, thus it has no effect on the handle of a later submit.
func markTORCHJobEnded(jobsDir string, jobID string, torchJobID string) error {
	stopMu.Lock()
	defer stopMu.Unlock()

	return updateStoredHandle(jobsDir, jobID, func(stored *models.PipelineJob) bool {
		if stored.TORCHJobID != torchJobID {
			return false
		}
		stored.EndedTORCHJobID = torchJobID
		return true
	})
}

// torchJobWithoutResult tells if the TORCH job that rejected a cancel with 409
// failed or was deleted. If the status is unknown, it returns false, because a
// completed TORCH job keeps its result and its handle must stay.
func torchJobWithoutResult(ctx context.Context, client *services.TORCHClient, torchJobID string, logger *lib.Logger) bool {
	status, err := client.ExtractionStatus(ctx, torchJobID)
	if err != nil {
		logger.Warn("Could not read the status of the TORCH job", "torch_job_id", torchJobID, "error", err)
		return false
	}
	return status == services.TORCHStatusFailed || status == services.TORCHStatusDeleted
}

// torchJobGone tells if TORCH rejected the cancel because the TORCH job does
// not exist. 410 tells this. 404 can also come from a TORCH server or a proxy
// without the $cancel route, thus a 404 counts only if the status URL of the
// TORCH job also answers 404 or 410.
func torchJobGone(ctx context.Context, client *services.TORCHClient, jobsDir string, jobID string, torchJobID string, err error, logger *lib.Logger) bool {
	switch torchStatus(err) {
	case http.StatusGone:
		return true
	case http.StatusNotFound:
		statusURL := storedExtractionURL(jobsDir, jobID, torchJobID)
		if statusURL == "" {
			return false
		}
		gone, probeErr := client.ExtractionGone(ctx, statusURL)
		if probeErr != nil {
			logger.Warn("Could not check if the TORCH job exists", "torch_job_id", torchJobID, "error", probeErr)
		}
		return gone
	default:
		return false
	}
}

// storedExtractionURL returns the status URL of the TORCH job from the state
// file, or "" if the state file has no handle for that TORCH job. A stop during
// a submit has only a job from before the submit, thus the URL comes from the
// state file.
func storedExtractionURL(jobsDir string, jobID string, torchJobID string) string {
	stored, err := LoadJob(jobsDir, jobID)
	if err != nil || stored.TORCHJobID != torchJobID {
		return ""
	}
	return stored.TORCHExtractionURL
}

// torchStatus returns the HTTP status of a TORCH error, or 0 for another error.
func torchStatus(err error) int {
	var torchErr *services.TORCHError
	if !errors.As(err, &torchErr) {
		return 0
	}
	return torchErr.StatusCode
}

// torchExtractionRunning tells if the job waits for a TORCH job that it
// submitted.
func torchExtractionRunning(job *models.PipelineJob) bool {
	step, found := models.GetStepByName(*job, models.StepTorchImport)
	return job.CurrentStep == string(models.StepTorchImport) &&
		found && step.Status == models.StepStatusInProgress &&
		job.TORCHJobID != ""
}

// UnattendedExtraction is a TORCH extraction job that no aether process polls:
// its aether job is stopped, but still has the job handle. Unlike an orphan, the
// handle is known, thus `pipeline continue` can re-attach.
type UnattendedExtraction struct {
	JobID      string
	TORCHJobID string
}

// UnattendedExtractions lists the stopped jobs that wait for a TORCH job that
// they submitted. A job that a died process left in_progress counts as
// stopped. A job whose state file cannot be loaded is skipped.
func UnattendedExtractions(jobsDir string) ([]UnattendedExtraction, error) {
	jobIDs, err := services.ListAllJobs(jobsDir)
	if err != nil {
		return nil, fmt.Errorf("failed to list jobs: %w", err)
	}
	var unattended []UnattendedExtraction
	for _, jobID := range jobIDs {
		job, err := LoadJob(jobsDir, jobID)
		if err != nil {
			continue
		}
		// The lock probe of EffectiveJobStatus is the expensive test, thus it comes last.
		torchJobID := runningTORCHJobID(job)
		if torchJobID != "" && services.EffectiveJobStatus(jobsDir, *job) == models.JobStatusStopped {
			unattended = append(unattended, UnattendedExtraction{JobID: jobID, TORCHJobID: torchJobID})
		}
	}
	return unattended, nil
}

// RunningTORCHJobID returns the ID of the TORCH job that the stored job waits
// for, or "" if it waits for none.
func RunningTORCHJobID(jobsDir string, jobID string) (string, error) {
	job, err := LoadJob(jobsDir, jobID)
	if err != nil {
		return "", fmt.Errorf("failed to load job: %w", err)
	}
	return runningTORCHJobID(job), nil
}

// runningTORCHJobID returns the ID of the TORCH job that the job waits for, or
// "" if it waits for none. A TORCH job in a final state does not run.
func runningTORCHJobID(job *models.PipelineJob) string {
	if !torchExtractionRunning(job) || job.EndedTORCHJobID == job.TORCHJobID {
		return ""
	}
	return job.TORCHJobID
}

// jobStopped tells if a stop is recorded for the job.
func jobStopped(jobsDir string, jobID string) bool {
	stopMu.Lock()
	defer stopMu.Unlock()
	return isStopped(jobsDir, jobID)
}

// isStopped is jobStopped for a caller that holds stopMu.
func isStopped(jobsDir string, jobID string) bool {
	return stoppedJobs[stopKey(jobsDir, jobID)]
}

// ResetStoppedJobsForTesting forgets every recorded stop, as a new process does.
func ResetStoppedJobsForTesting() {
	stopMu.Lock()
	defer stopMu.Unlock()
	stoppedJobs = map[string]bool{}
	submits = map[string]chan string{}
}

// stopKey identifies the state file, because one job ID can name different jobs
// in different job directories.
func stopKey(jobsDir string, jobID string) string {
	return services.GetStateFilePath(jobsDir, jobID)
}
