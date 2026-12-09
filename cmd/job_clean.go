package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// jobLayout returns the directory layout of the job.
func jobLayout(config *models.ProjectConfig, job *models.PipelineJob) services.JobLayout {
	return services.NewJobLayout(config.JobsDir, job.JobID, job.Config.Pipeline.EnabledSteps)
}

// refuseCleanThroughWaitDirs stops a run with --clean when a wait directory of a
// later wait step has content. --clean never deletes a wait directory, and the
// content would stay in place and shadow the new output of the earlier step.
func refuseCleanThroughWaitDirs(config *models.ProjectConfig, job *models.PipelineJob, stepName models.StepName, clean bool) error {
	if !clean {
		return nil
	}
	for _, dir := range jobLayout(config, job).WaitDirsAfter(stepName) {
		hasContent, err := lib.DirHasEntries(dir)
		if err != nil {
			return fmt.Errorf("failed to read wait directory %s: %w", dir, err)
		}
		if hasContent {
			return fmt.Errorf("the wait directory %s has content: --clean does not delete wait directories\n\n"+
				"Move or delete the content of the directory, then run the command again", dir)
		}
	}
	return nil
}

// refuseUncleanedRerun stops a forced re-run of a completed step when --clean is
// not set and an output directory that --clean would clean has content. The
// dimp and validation steps skip each input file that has output, so old output
// of the step or of a later step would stay in use.
func refuseUncleanedRerun(config *models.ProjectConfig, job *models.PipelineJob, stepName models.StepName, clean bool) error {
	if clean {
		return nil
	}
	if s, ok := models.GetStepByName(*job, stepName); !ok || s.Status != models.StepStatusCompleted {
		return nil
	}
	withContent, err := dirsWithContent(jobLayout(config, job).OutputDirsFrom(stepName))
	if err != nil {
		return err
	}
	if len(withContent) == 0 {
		return nil
	}
	return fmt.Errorf("step '%s' already completed and these output directories are not empty: %s\n"+
		"The old output stays, and the dimp and validation steps skip each input file that has output\n\n"+
		"Add --clean to delete the output of the step and of all later steps before the re-run", stepName, strings.Join(withContent, ", "))
}

// dirsWithContent returns the directories of dirs that have content.
func dirsWithContent(dirs []string) ([]string, error) {
	var withContent []string
	for _, dir := range dirs {
		hasContent, err := lib.DirHasEntries(dir)
		if err != nil {
			return nil, fmt.Errorf("failed to read output directory %s: %w", dir, err)
		}
		if hasContent {
			withContent = append(withContent, dir)
		}
	}
	return withContent, nil
}

// cleanCountdownSeconds is the time that a user at a terminal has to stop
// --clean with Ctrl-C before it changes the job.
const cleanCountdownSeconds = 5

// cleanIsTerminal and cleanCountdownTick are variables so that tests can run
// the countdown without a terminal and without a wait.
var (
	cleanIsTerminal    = stdoutIsTerminal
	cleanCountdownTick = time.Sleep
)

// stdoutIsTerminal reports whether stdout is a terminal.
func stdoutIsTerminal() bool {
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// printDirs prints the heading and each directory.
func printDirs(heading string, dirs []string) {
	fmt.Println(heading)
	for _, dir := range dirs {
		fmt.Printf("  %s\n", dir)
	}
}

var errStopBeforeClean = errors.New("aether job stop asked to stop the job before --clean deleted the output; the output is unchanged")

func countDownBeforeClean(requested func() bool) error {
	if !cleanIsTerminal() {
		return nil
	}
	for s := cleanCountdownSeconds; s > 0; s-- {
		fmt.Printf("\rThe deletion starts in %d s. Press Ctrl-C to stop. ", s)
		cleanCountdownTick(time.Second)
		if requested() {
			fmt.Println()
			return errStopBeforeClean
		}
	}
	fmt.Println()
	return nil
}

// refuseStopBeforeClean stops a --clean run when `aether job stop` asked for a
// stop. It runs right before the deletion, with the stop triggers installed.
func refuseStopBeforeClean(requested func() bool) error {
	if cleanFlag && requested() {
		return errStopBeforeClean
	}
	return nil
}

// deleteDirContents deletes the content of each directory.
func deleteDirContents(dirs []string) error {
	for _, dir := range dirs {
		if err := lib.RemoveDirContents(dir); err != nil {
			return fmt.Errorf("failed to delete the content of %s: %w", dir, err)
		}
	}
	return nil
}

// finishDeletion empties the directories that the job records as open, then
// clears the record and saves the job. Until the record is clear, the next run
// empties the directories again before a step runs, so old output cannot stay
// in use after a deletion that stopped halfway.
func finishDeletion(job *models.PipelineJob, config *models.ProjectConfig) error {
	if err := deleteDirContents(job.PendingCleanDirs); err != nil {
		return err
	}
	job.PendingCleanDirs = nil
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}
	return nil
}

// finishPendingClean completes a deletion of an earlier --clean run that did
// not finish. The caller holds the job lock and loaded the job after the lock.
func finishPendingClean(job *models.PipelineJob, config *models.ProjectConfig) error {
	if len(job.PendingCleanDirs) == 0 {
		return nil
	}
	printDirs("Completing the deletion of an earlier --clean run in these directories:", job.PendingCleanDirs)
	return finishDeletion(job, config)
}

// announceClean prints the directories that --clean deletes, then counts down at
// a terminal. It runs before any write, so a Ctrl-C in the countdown leaves the
// job and the files unchanged.
func announceClean(job *models.PipelineJob, stepName models.StepName, config *models.ProjectConfig, requested func() bool) error {
	withContent, err := dirsWithContent(jobLayout(config, job).OutputDirsFrom(stepName))
	if err != nil {
		return err
	}
	if len(withContent) > 0 {
		printDirs("--clean deletes the content of these directories after the preflight checks:", withContent)
		return countDownBeforeClean(requested)
	}
	return nil
}

// cleanStepOutput deletes the content of the output directory of the step and of
// every later step, and keeps the directories. The step and every later step go
// back to pending, because their output is gone. The caller holds the job lock.
func cleanStepOutput(job *models.PipelineJob, stepName models.StepName, config *models.ProjectConfig) error {
	withContent, err := dirsWithContent(jobLayout(config, job).OutputDirsFrom(stepName))
	if err != nil {
		return err
	}
	// The reset and the directories are saved before the deletion, so a deletion
	// that stops halfway leaves no completed step without output, and the next
	// run completes the deletion.
	*job = models.ResetStepAndDownstream(*job, stepName)
	*job = models.UpdateJobStatus(*job, models.JobStatusInProgress)
	job.PendingCleanDirs = withContent
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}
	return finishDeletion(job, config)
}
