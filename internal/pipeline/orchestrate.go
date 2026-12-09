package pipeline

import (
	"errors"
	"fmt"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// RunOptions carries orchestration-loop settings.
type RunOptions struct {
	NoProgress bool
	// Lookup becomes StepContext.Lookup of each step.
	Lookup *services.LookupFile
}

// RunLoop drives a job from its current step to completion or a wait-step pause.
// It is the single loop shared by pipeline start and continue: it claims the job
// as in_progress, executes the current step through runStep, persists after the
// step, advances to the next, and completes the job when no step remains. On
// ErrPaused it stops cleanly (the job becomes waiting); on any other step error
// it fails the job. UpdateJob drops every write after a recorded stop.
//
// The job must already be positioned at the step to run (CurrentStep set). Fake
// steps injected via SetStepRegistryForTesting make this loop unit-testable
// without real services.
func RunLoop(job *models.PipelineJob, logger *lib.Logger, opts RunOptions) (*models.PipelineJob, error) {
	for {
		stepName := models.StepName(job.CurrentStep)
		step, ok := stepLookup(stepName)
		if !ok {
			return job, fmt.Errorf("unknown step: %s", stepName)
		}

		// A resumed job carries the status that stopped it (stopped or waiting).
		// The loop owns the job while a step runs, so claim it before the step
		// starts: state persisted during the step must not report the old stop.
		var err error
		if job, err = claimJob(job); err != nil {
			return job, err
		}

		ctx := &StepContext{
			Job:          job,
			Layout:       services.NewJobLayout(job.Config.JobsDir, job.JobID, job.Config.Pipeline.EnabledSteps),
			Logger:       logger,
			ShowProgress: !opts.NoProgress,
			Lookup:       opts.Lookup,
		}

		if err := runStep(step, ctx); err != nil {
			return settleFailedStep(job, err, logger)
		}

		next, finished, err := finishStep(job, stepName)
		if err != nil || finished {
			return next, err
		}
		job = next
	}
}

// claimJob sets the status of the job to in progress and saves it. It returns
// the job unchanged when the job is in progress already.
func claimJob(job *models.PipelineJob) (*models.PipelineJob, error) {
	if job.Status == models.JobStatusInProgress {
		return job, nil
	}
	running := models.UpdateJobStatus(*job, models.JobStatusInProgress)
	if err := UpdateJob(running.Config.JobsDir, &running); err != nil {
		return &running, fmt.Errorf("failed to save job state: %w", err)
	}
	return &running, nil
}

// settleFailedStep saves the job state after a step returned an error. A pause
// leaves the job waiting; any other error fails the job.
func settleFailedStep(job *models.PipelineJob, stepErr error, logger *lib.Logger) (*models.PipelineJob, error) {
	if errors.Is(stepErr, ErrPaused) {
		paused := models.UpdateJobStatus(*job, models.JobStatusWaiting)
		_ = UpdateJob(paused.Config.JobsDir, &paused)
		return &paused, ErrPaused
	}
	failed := FailJob(job, stepErr.Error())
	if saveErr := UpdateJob(job.Config.JobsDir, failed); saveErr != nil {
		logger.Error("Failed to save failed job state", "error", saveErr)
	}
	return failed, stepErr
}

// finishStep saves the job after a step succeeded. It completes the job after
// the last step and reports true. Otherwise it returns the job at the next step.
func finishStep(job *models.PipelineJob, stepName models.StepName) (*models.PipelineJob, bool, error) {
	if err := UpdateJob(job.Config.JobsDir, job); err != nil {
		return job, false, fmt.Errorf("failed to save job state: %w", err)
	}

	if job.Config.Pipeline.GetNextStep(stepName) == "" {
		completed := CompleteJob(job)
		if err := UpdateJob(job.Config.JobsDir, completed); err != nil {
			return completed, true, fmt.Errorf("failed to save job state: %w", err)
		}
		return completed, true, nil
	}

	advanced, err := AdvanceToNextStep(job)
	if err != nil {
		return job, false, fmt.Errorf("failed to advance to next step: %w", err)
	}
	if err := UpdateJob(advanced.Config.JobsDir, advanced); err != nil {
		return advanced, false, fmt.Errorf("failed to save job state: %w", err)
	}
	return advanced, false, nil
}
