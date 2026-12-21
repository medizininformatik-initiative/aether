package cmd

import (
	"errors"
	"fmt"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// acquireJobLock takes the job lock. Tests replace it to change the job
// between the stop request check and the lock.
var acquireJobLock = services.AcquireJobLock

// newStopRequestCheck is a variable so that tests can replace the stop request check.
var newStopRequestCheck = services.NewStopRequestCheck

// lockedJob is a job that this process has locked and loaded.
type lockedJob struct {
	job           *models.PipelineJob
	stopRequested func() bool
	lock          *services.JobLock
}

// lockAndLoadJob does the three steps of each command that changes a job, in
// this order: it reads the stop request that exists now, takes the job lock,
// and loads the job. The order matters. A stop request that exists before the
// lock is stale. Another process can change the job until the lock is held, so
// the job loads only with the lock. The lock does not create the job
// directory, so a job ID that names no job fails here.
// action completes the sentence "cannot ..." in the error.
func lockAndLoadJob(jobsDir, jobID, action string, logger *lib.Logger) (*lockedJob, error) {
	stopRequested := newStopRequestCheck(jobsDir, jobID)
	lock, err := acquireJobLock(jobsDir, jobID, logger)
	if err != nil {
		return nil, lockError(action, err)
	}
	job, err := pipeline.LoadJob(jobsDir, jobID)
	if err != nil {
		releaseJobLock(lock, logger)
		return nil, fmt.Errorf("failed to load job: %w", err)
	}
	return &lockedJob{job: job, stopRequested: stopRequested, lock: lock}, nil
}

// lockError words the failure to take the job lock. Only a lock that another
// process holds gets the hint about another process.
func lockError(action string, err error) error {
	if errors.Is(err, services.ErrJobLocked) {
		return fmt.Errorf("cannot %s: %w\n\nAnother process may be working on this job. Wait for it to complete or check its status with 'pipeline status'", action, err)
	}
	return fmt.Errorf("cannot %s: %w", action, err)
}

func (l *lockedJob) release(logger *lib.Logger) {
	releaseJobLock(l.lock, logger)
}
