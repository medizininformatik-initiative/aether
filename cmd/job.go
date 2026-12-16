package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/preflight"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// statusFieldWidth is the display width of the combined status symbol + text
// column, matching the "%-24s" header allocation. The longest text is
// "stopped (process died)" plus the symbol and a space.
const statusFieldWidth = 24

// jobCmd represents the job command group
var jobCmd = &cobra.Command{
	Use:   "job",
	Short: "Manage pipeline jobs",
	Long: `Manage pipeline jobs: list, inspect, and control job execution.

Available subcommands:
  list - List all pipeline jobs
  run  - Execute a specific pipeline step manually
  stop - Stop a job and cancel its TORCH job`,
}

// jobListCmd represents the job list command
var jobListCmd = &cobra.Command{
	Use:   "list <config>",
	Short: "List all pipeline jobs",
	Long: `List all pipeline jobs in the jobs directory.

Arguments:
  <config>  Path to aether.yaml (required, first positional)

Shows:
  • Job ID (YYYYMMDD_HHMM_UUID or legacy UUID)
  • Status (✓ completed, → in_progress, ✗ failed, ○ pending, ■ stopped, ‖ waiting)
  • Current step being executed
  • Total files processed
  • Retry count for current step
  • Job age (elapsed time since creation)

Jobs are sorted by creation time (newest first).

Status Symbols:
  ✓  - Job completed successfully
  →  - Job in progress
  ✗  - Job failed
  ○  - Job pending
  ■  - Job stopped (no process runs it; use 'pipeline continue')
  ‖  - Job waits at the wait step (use 'pipeline continue')

Examples:
  # List all jobs
  aether job list aether.yaml

  # Continuously monitor all jobs
  watch -n 5 aether job list aether.yaml

Typical Workflow:
  1. Start pipeline:  aether pipeline start aether.yaml crtdl.json
  2. List jobs:       aether job list aether.yaml
  3. Get job ID from list
  4. Check status:    aether pipeline status aether.yaml <job-id>`,
	Args: cobra.ExactArgs(1),
	RunE: runJobList,
}

// jobRunCmd represents the job run command
var jobRunCmd = &cobra.Command{
	Use:   "run <config> <job-id> --step <step-name>",
	Short: "Execute a specific pipeline step manually",
	Long: `Execute a specific pipeline step for a job manually.

Arguments:
  <config>  Path to aether.yaml (required, first positional)
  <job-id>  Pipeline job ID (required, second positional)

This command allows you to run individual pipeline steps independently,
useful for:
  • Reprocessing a failed step
  • Running optional steps selectively
  • Testing individual steps
  • Manual recovery after errors

Available Steps:
  torch             - Import FHIR data from TORCH via CRTDL or TORCH result URL
  local_import      - Import FHIR data from a local directory
  http_import       - Import FHIR data from an HTTP URL
  dimp              - Pseudonymize data via DIMP service
  validation        - Validate FHIR data against a FHIR validation service
  flattening        - Flatten FHIR data to CSV via fhir-flattener
  send              - Send data to the configured transfer target

Prerequisites:
  • The step must be enabled in project configuration
  • Prerequisite steps must be completed (e.g., import before dimp)
  • Job must exist and be in a valid state
  • An already-completed step is not run again unless --clean is passed
  • The dimp and validation steps skip each input file that has output.
    --clean deletes the content of the output directory of the step and of all
    later steps, sets these steps to pending, and then runs the step. It also
    works on a step that is not completed. It does not delete wait directories (<step>_wait). If a wait
    directory of a later wait step has content, the command stops.
  • The job keeps a copy of the configuration. If the config file differs from
    that copy, the command stops and names the keys that differ. --apply-config
    applies the config file to the job and runs the step with it.
  • --force is deprecated. It does what --apply-config does, and it allows a
    run of a completed step if the step and all later steps have no output.
    It never deletes output. It will be removed in a later release.
  • The job runs with the jobs_dir of the config file, because the command
    loads the job from that directory
  • pipeline.enabled_steps cannot change for an existing job, also with
    --apply-config

Examples:
  # Run local import step manually
  aether job run aether.yaml abc123 --step local_import

  # Run DIMP pseudonymization step
  aether job run aether.yaml abc123 --step dimp

  # Apply a corrected config file to the job and run the step with it
  aether job run aether.yaml abc123 --step dimp --apply-config

  # Delete the output of the dimp step and of all later steps, and process
  # all input files again, also when the dimp step is completed
  aether job run aether.yaml abc123 --step dimp --clean

Error Handling:
  • Transient errors (network, 5xx) are retried automatically
  • Non-transient errors (4xx, validation) stop execution
  • Use 'pipeline status' to check step status after execution`,
	Args: cobra.ExactArgs(2),
	RunE: runJobRun,
}

// jobStopCmd represents the job stop command
var jobStopCmd = &cobra.Command{
	Use:   "stop <config> <job-id>",
	Short: "Stop a job and cancel its TORCH job",
	Long: `Stop a job for good.

Arguments:
  <config>  Path to aether.yaml (required, first positional)
  <job-id>  Pipeline job ID (required, second positional)

If a process runs the job, this command asks that process to stop and waits
until it ends. At most 30 seconds. If the job waits for a TORCH job, the
command cancels that TORCH job on the TORCH server.

If no process runs the job, the command sets the job status to stopped and
cancels the TORCH job.

The cancel does not delete the TORCH job. The TORCH server keeps the TORCH job
and its data on its disk.

A job that is completed or failed cannot be stopped.

Examples:
  # Stop a job
  aether job stop aether.yaml 20240115_1030_550e8400-e29b-41d4-a716-446655440000

  # Start the job again with a new TORCH extraction
  aether pipeline continue aether.yaml 20240115_1030_550e8400-e29b-41d4-a716-446655440000`,
	Args: cobra.ExactArgs(2),
	RunE: runJobStop,
}

var (
	stepFlag        string
	forceFlag       bool
	cleanFlag       bool
	applyConfigFlag bool
)

// forceDeprecation is the warning that --force prints. runJobRun prints it
// itself, so that --force stays in the help and the warning names both new flags.
const forceDeprecation = "--force is deprecated and will be removed in a later release. Use --apply-config to apply the config file to the job, and --clean to delete the output and run a completed step again"

func init() {
	rootCmd.AddCommand(jobCmd)
	jobCmd.AddCommand(jobListCmd)
	jobCmd.AddCommand(jobRunCmd)
	jobCmd.AddCommand(jobStopCmd)

	// Add --step flag to job run command
	jobRunCmd.Flags().StringVar(&stepFlag, "step", "", "Pipeline step to execute (required)")
	if err := jobRunCmd.MarkFlagRequired("step"); err != nil {
		panic(fmt.Sprintf("failed to mark 'step' flag as required: %v", err))
	}
	jobRunCmd.Flags().BoolVar(&applyConfigFlag, "apply-config", false, "Apply the config file to the job")
	jobRunCmd.Flags().BoolVar(&forceFlag, "force", false, "Deprecated: use --apply-config, and --clean to run a completed step again")
	jobRunCmd.Flags().BoolVar(&cleanFlag, "clean", false, "Delete the output of the step and of all later steps, then run the step, also when it is completed")
}

func runJobList(cmd *cobra.Command, args []string) error {
	cfgPath := args[0]

	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// List all job IDs
	jobIDs, err := services.ListAllJobs(config.JobsDir)
	if err != nil {
		return fmt.Errorf("failed to list jobs: %w", err)
	}

	if len(jobIDs) == 0 {
		fmt.Println("No jobs found")
		return nil
	}

	// Load each job and display summary
	type jobSummary struct {
		ID         string
		Status     models.JobStatus
		StatusText string
		Step       string
		Files      int
		CreatedAt  time.Time
		ElapsedStr string
	}

	var jobs []jobSummary
	for _, jobID := range jobIDs {
		job, err := pipeline.LoadJob(config.JobsDir, jobID)
		if err != nil {
			lib.DefaultLogger.Warn("Failed to load job", "job_id", jobID, "error", err)
			continue
		}

		elapsed := time.Since(job.CreatedAt)
		elapsedStr := formatDuration(elapsed)

		resolved := services.ResolveJobStatus(config.JobsDir, *job)
		jobs = append(jobs, jobSummary{
			ID:         job.JobID,
			Status:     resolved.Status,
			StatusText: resolved.Text,
			Step:       job.CurrentStep,
			Files:      job.TotalFiles,
			CreatedAt:  job.CreatedAt,
			ElapsedStr: elapsedStr,
		})
	}

	// Sort by creation time (newest first)
	sort.Slice(jobs, func(i, j int) bool {
		return jobs[i].CreatedAt.After(jobs[j].CreatedAt)
	})

	// Print table header
	fmt.Printf("%-52s %-24s %-20s %-8s %s\n", "JOB ID", "STATUS", "STEP", "FILES", "AGE")
	fmt.Println("-----------------------------------------------------------------------------------------------------------------------")

	// Print jobs
	for _, j := range jobs {
		fmt.Printf("%-52s %s %-20s %-8d %s\n",
			j.ID,
			formatStatusField(getJobStatusSymbol(j.Status), j.StatusText),
			j.Step,
			j.Files,
			j.ElapsedStr,
		)
	}

	fmt.Printf("\nTotal: %d jobs\n", len(jobs))

	return nil
}

// formatStatusField builds the STATUS column content padded to statusFieldWidth
// display columns. Go's fmt width specifier pads by rune count, which mismatches
// terminal display width for East Asian Ambiguous symbols like → (U+2192) and
// ○ (U+25CB); runewidth handles the LANG/LC_CTYPE-driven width correctly.
func formatStatusField(symbol string, statusText string) string {
	return runewidth.FillRight(symbol+" "+statusText, statusFieldWidth)
}

func getJobStatusSymbol(status models.JobStatus) string {
	switch status {
	case models.JobStatusCompleted:
		return "✓"
	case models.JobStatusInProgress:
		return "→"
	case models.JobStatusFailed:
		return "✗"
	case models.JobStatusPending:
		return "○"
	case models.JobStatusStopped:
		return "■"
	case models.JobStatusWaiting:
		return "‖"
	default:
		return " "
	}
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	return fmt.Sprintf("%dd", days)
}

const (
	stopProcessWait = 30 * time.Second
	stopProcessPoll = 100 * time.Millisecond
)

func runJobStop(cmd *cobra.Command, args []string) error {
	cfgPath := args[0]
	jobID := args[1]

	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	return stopJob(config.JobsDir, cfgPath, jobID, stopProcessWait, stopProcessPoll, cmd.OutOrStdout(), lib.DefaultLogger)
}

// stopJob stops the job under the job lock. If a process holds the lock, it
// asks that process to stop and waits for the lock to go. Then it takes the
// lock and stops the job itself: this cancels the TORCH job again, because the
// cancel of the process can have failed, and it stops a job whose process died
// without a record of the stop.
// It returns an error if the job ended before, or if the TORCH cancel fails.
// The job stays stopped in the second case.
func stopJob(
	jobsDir string,
	cfgPath string,
	jobID string,
	wait time.Duration,
	poll time.Duration,
	out io.Writer,
	logger *lib.Logger,
) error {
	if _, err := pipeline.LoadJob(jobsDir, jobID); err != nil {
		return fmt.Errorf("failed to load job: %w", err)
	}

	lock, err := services.AcquireJobLock(jobsDir, jobID, logger)
	if err != nil {
		if err := stopRunningJob(jobsDir, jobID, wait, poll); err != nil {
			return err
		}
		lock, err = services.AcquireJobLock(jobsDir, jobID, logger)
		if err != nil {
			return fmt.Errorf("failed to lock job %s to stop it: %w", jobID, err)
		}
	}
	defer releaseJobLock(lock, logger)

	if err := pipeline.StopIdleJob(context.Background(), jobsDir, jobID, logger); err != nil {
		var ended *pipeline.JobEndedError
		if errors.As(err, &ended) {
			return err
		}
		var cancelErr *pipeline.TORCHCancelError
		if errors.As(err, &cancelErr) {
			return fmt.Errorf("job %s is stopped, but %w", jobID, err)
		}
		return fmt.Errorf("failed to stop job %s: %w", jobID, err)
	}
	reportStopped(out, cfgPath, jobID)
	reportCancelledTORCHJob(out, jobsDir, jobID)
	return nil
}

// stopRunningJob asks the process that holds the job lock to stop, and waits
// for the lock to go. That process records the stop and cancels the TORCH job.
// The time limit wait applies only until the process records the stop. After
// that, the process ends on its own: the TORCH cancel and a submit in progress
// have time limits of their own.
func stopRunningJob(jobsDir string, jobID string, wait time.Duration, poll time.Duration) error {
	if err := services.RequestStop(jobsDir, jobID); err != nil {
		return fmt.Errorf("failed to ask the job process to stop: %w", err)
	}
	defer func() { _ = services.ClearStopRequest(jobsDir, jobID) }()

	deadline := time.Now().Add(wait)
	for {
		locked, err := services.IsJobLocked(jobsDir, jobID)
		if err != nil {
			return fmt.Errorf("failed to check the lock of job %s: %w", jobID, err)
		}
		if !locked {
			break
		}
		if time.Now().After(deadline) && !stopRecorded(jobsDir, jobID) {
			return fmt.Errorf("the process of job %s did not end in %s", jobID, wait)
		}
		time.Sleep(poll)
	}
	return nil
}

func stopRecorded(jobsDir string, jobID string) bool {
	job, err := pipeline.LoadJob(jobsDir, jobID)
	return err == nil && job.Status == models.JobStatusStopped
}

func reportStopped(out io.Writer, cfgPath string, jobID string) {
	_, _ = fmt.Fprintf(out, "Job %s stopped\n", jobID)
	_, _ = fmt.Fprintf(out, "Continue it with: aether pipeline continue %s %s\n", cfgPath, jobID)
}

// reportCancelledTORCHJob tells that the cancel does not delete the TORCH job.
// TORCH keeps a cancelled TORCH job and its data until a delete.
func reportCancelledTORCHJob(out io.Writer, jobsDir string, jobID string) {
	job, err := pipeline.LoadJob(jobsDir, jobID)
	if err != nil || job.CancelledTORCHJobID == "" {
		return
	}
	_, _ = fmt.Fprintf(out,
		"TORCH job %s is cancelled. The cancel does not delete it: the TORCH server keeps the TORCH job and its data.\n",
		job.CancelledTORCHJobID)
}

// acquireJobLock takes the job lock for job run. Tests replace it to change the
// job between the first load and the lock.
var acquireJobLock = services.AcquireJobLock

// loadRunTarget validates the step flag, loads the config file, and checks that
// the job exists. The lock creates the job directory, so a job ID that names no
// job must stop before the lock.
func loadRunTarget(cfgPath, jobID string) (models.StepName, *models.ProjectConfig, error) {
	stepName, err := validateStepName(stepFlag)
	if err != nil {
		return "", nil, err
	}
	config, err := loadRunConfig(cfgPath, stepName)
	if err != nil {
		return "", nil, err
	}
	if _, err := pipeline.LoadJob(config.JobsDir, jobID); err != nil {
		return "", nil, fmt.Errorf("failed to load job: %w", err)
	}
	return stepName, config, nil
}

// loadCheckedJob loads the job, finishes a pending clean, refuses a blocked
// run, and announces a --clean. The caller holds the job lock.
func loadCheckedJob(out io.Writer, config *models.ProjectConfig, jobID string, stepName models.StepName, requested func() bool) (*models.PipelineJob, error) {
	job, err := loadRunnableJob(config, jobID, stepName)
	if err != nil {
		return nil, err
	}
	if err := finishPendingClean(job, config); err != nil {
		return nil, err
	}
	if err := refuseBlockedRun(out, config, job, stepName); err != nil {
		return nil, err
	}
	if cleanFlag {
		if err := announceClean(job, stepName, config, requested); err != nil {
			return nil, err
		}
	}
	return job, nil
}

func warnIfForceUsed(w io.Writer) {
	if forceFlag {
		_, _ = fmt.Fprintf(w, "Warning: %s\n", forceDeprecation)
	}
}

// newStopRequestCheck is a variable so that tests can replace the stop request check.
var newStopRequestCheck = services.NewStopRequestCheck

func runJobRun(cmd *cobra.Command, args []string) error {
	warnIfForceUsed(cmd.ErrOrStderr())
	cfgPath := args[0]
	jobID := args[1]

	stepName, config, err := loadRunTarget(cfgPath, jobID)
	if err != nil {
		return err
	}

	logger := lib.NewLogger(commandLogLevel())
	defer func() { _ = logger.Close() }()

	stopRequested := newStopRequestCheck(config.JobsDir, jobID)
	lock, err := acquireJobLock(config.JobsDir, jobID, logger)
	if err != nil {
		return fmt.Errorf("cannot execute step: %w\n\nAnother process may be working on this job. Wait for it to complete or check its status with 'pipeline status'", err)
	}
	defer releaseJobLock(lock, logger)

	// Another process can change the job until the lock is held, so the job
	// loads and the checks run only with the lock.
	job, err := loadCheckedJob(cmd.OutOrStdout(), config, jobID, stepName, stopRequested)
	if err != nil {
		return err
	}

	lookup, err := prepareLockedRun(job, config, stepName, logger)
	if err != nil {
		return err
	}

	defer installStopTriggers(config.JobsDir, jobID, stopRequested, logger)()

	if err := refuseStopBeforeClean(stopRequested); err != nil {
		return err
	}

	// Execute the step (with lock held). executeStepManually already contextualizes
	// every error path, so return it as-is rather than double-wrapping.
	if err := executeStepManually(job, stepName, config, logger, rerunAllowed(), cleanFlag, lookup); err != nil {
		return err
	}

	fmt.Printf("\n✓ Step '%s' completed successfully\n", stepName)

	return nil
}

func refuseBlockedRun(out io.Writer, config *models.ProjectConfig, job *models.PipelineJob, stepName models.StepName) error {
	if err := refuseCompletedStep(*job, stepName, rerunAllowed()); err != nil {
		return err
	}
	if err := refuseUncleanedRerun(config, job, stepName, cleanFlag); err != nil {
		return err
	}
	if err := refuseCleanThroughWaitDirs(config, job, stepName, cleanFlag); err != nil {
		return err
	}
	return refuseUnappliedConfigChange(out, config, job, applyConfigRequested())
}

// prepareLockedRun applies the config file to the job when --apply-config or
// --force is set, and runs the preflight of the step. It returns the lookup file
// that the preflight loaded. The caller holds the job lock.
func prepareLockedRun(job *models.PipelineJob, config *models.ProjectConfig, stepName models.StepName, logger *lib.Logger) (*services.LookupFile, error) {
	if applyConfigRequested() {
		if err := applyConfigToJob(job, config); err != nil {
			return nil, err
		}
	}
	return runJobPreflight(config.JobsDir, job.JobID, preflight.ForStep(*job, stepName), logger)
}

// reconcileConfigWithJob copies the values of the start flags of the job into
// config, and returns the keys in which config then differs from the
// configuration that the job keeps.
func reconcileConfigWithJob(out io.Writer, config *models.ProjectConfig, job *models.PipelineJob) []string {
	keepStartFlagValues(out, config, job)
	return models.DiffConfigKeys(job.Config, *config)
}

// applyConfigToJob replaces the configuration that the job keeps, which the
// preflight and the step read, and saves the job. The caller holds the job
// lock.
func applyConfigToJob(job *models.PipelineJob, config *models.ProjectConfig) error {
	job.Config = *config
	forgetOverriddenStartFlags(job)
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}
	return nil
}

// forgetOverriddenStartFlags clears the recorded value of a start flag when the
// config file gave the job another value. The value of the job then comes from
// the config file, so removing it from the file later is a difference.
func forgetOverriddenStartFlags(job *models.PipelineJob) {
	flags := job.StartFlags
	if flags == nil {
		return
	}
	if dir := job.Config.Services.LocalImport.Dir; dir != "" && dir != flags.LocalImportDir {
		flags.LocalImportDir = ""
	}
	if path := job.Config.Services.DIMP.AnonymizationConfig; path != "" && path != flags.AnonymizationConfig {
		flags.AnonymizationConfig = ""
	}
}

// refuseUnappliedConfigChange stops a run that does not apply the config file
// when the file differs from the configuration of the job. When it applies the
// file, it tells out which keys change. The error and the message name keys
// only, because the configuration holds credentials. It reconciles config also
// when it applies the file, because the start flag values must be in the config
// that the job gets.
func refuseUnappliedConfigChange(out io.Writer, config *models.ProjectConfig, job *models.PipelineJob, apply bool) error {
	keys := reconcileConfigWithJob(out, config, job)
	if len(keys) == 0 {
		return nil
	}
	if apply {
		_, _ = fmt.Fprintf(out, "Applying the config file to the job. These keys change: %s\n", strings.Join(keys, ", "))
		return nil
	}
	return fmt.Errorf("the config file differs from the configuration that the job keeps in these keys: %s\n\nAdd --apply-config to apply the config file to the job", strings.Join(keys, ", "))
}

// loadRunConfig loads the configuration and checks that the step is enabled.
func loadRunConfig(cfgPath string, stepName models.StepName) (*models.ProjectConfig, error) {
	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load configuration: %w", err)
	}
	if !isStepEnabledInConfig(config, stepName) {
		return nil, fmt.Errorf("step '%s' is not enabled in configuration (check enabled_steps in config file)", stepName)
	}
	return config, nil
}

// loadRunnableJob loads the job. It checks that the steps of the job agree
// with config, that the prerequisite step is completed and that an import step
// accepts the input type of the job. The caller holds the job lock.
func loadRunnableJob(config *models.ProjectConfig, jobID string, stepName models.StepName) (*models.PipelineJob, error) {
	job, err := pipeline.LoadJob(config.JobsDir, jobID)
	if err != nil {
		return nil, fmt.Errorf("failed to load job: %w", err)
	}

	// The job loaded from this directory, so it is authoritative: a stored
	// relative jobs_dir resolves against the working directory of an earlier run.
	job.Config.JobsDir = config.JobsDir

	if err := checkJobFitsConfig(config, job); err != nil {
		return nil, err
	}

	fmt.Printf("Job: %s\n", job.JobID)
	fmt.Printf("Executing step: %s\n\n", stepName)

	if err := checkStepCanRun(job, stepName); err != nil {
		return nil, err
	}
	return job, nil
}

// checkStepCanRun checks the prerequisite step, and for an import step the
// input type of the job.
func checkStepCanRun(job *models.PipelineJob, stepName models.StepName) error {
	if canRun, prerequisite := models.CanRunStep(*job, stepName); !canRun {
		return fmt.Errorf("cannot run step '%s': prerequisite step '%s' must be completed first", stepName, prerequisite)
	}
	if isImportStep(stepName) {
		return validateImportStepMatchesInput(job, stepName)
	}
	return nil
}

// checkJobFitsConfig refuses a config file that asks for a change that an
// existing job cannot take. --apply-config does not lift this refusal.
func checkJobFitsConfig(config *models.ProjectConfig, job *models.PipelineJob) error {
	if steps := jobStepNames(job); !slices.Equal(config.Pipeline.EnabledSteps, steps) {
		return fmt.Errorf("pipeline.enabled_steps of the config file does not agree with the steps of the job: the steps of an existing job cannot change\n\nThe job has the steps %s, in this order. The config file enables %s.\nSet pipeline.enabled_steps to the steps of the job",
			joinStepNames(steps), joinStepNames(config.Pipeline.EnabledSteps))
	}
	return nil
}

func joinStepNames(steps []models.StepName) string {
	names := make([]string, len(steps))
	for i, step := range steps {
		names[i] = string(step)
	}
	return strings.Join(names, ", ")
}

func jobStepNames(job *models.PipelineJob) []models.StepName {
	names := make([]models.StepName, len(job.Steps))
	for i, step := range job.Steps {
		names[i] = step.Name
	}
	return names
}

// validateStepName validates and converts step flag to StepName type
func validateStepName(step string) (models.StepName, error) {
	validSteps := map[string]models.StepName{
		"torch":        models.StepTorchImport,
		"local_import": models.StepLocalImport,
		"http_import":  models.StepHttpImport,
		"dimp":         models.StepDIMP,
		"validation":   models.StepValidation,
		"flattening":   models.StepFlattening,
		"send":         models.StepSend,
	}

	stepName, ok := validSteps[step]
	if !ok {
		return "", fmt.Errorf("invalid step name '%s'. Valid steps: torch, local_import, http_import, dimp, validation, flattening, send", step)
	}

	return stepName, nil
}

// isStepEnabledInConfig checks if a step is enabled in the project configuration
func isStepEnabledInConfig(config *models.ProjectConfig, stepName models.StepName) bool {
	for _, enabled := range config.Pipeline.EnabledSteps {
		if enabled == stepName {
			return true
		}
	}
	return false
}

// rerunAllowed tells whether the flags allow a run of a completed step.
// --force never implies --clean.
func rerunAllowed() bool { return cleanFlag || forceFlag }

func applyConfigRequested() bool { return applyConfigFlag || forceFlag }

func refuseCompletedStep(job models.PipelineJob, stepName models.StepName, rerun bool) error {
	if s, ok := models.GetStepByName(job, stepName); ok && s.Status == models.StepStatusCompleted && !rerun {
		return fmt.Errorf("step '%s' already completed; pass --clean to delete its output and run it again", stepName)
	}
	return nil
}

// executeStepManually runs a single pipeline step through the shared RunStep seam —
// the same lifecycle the automatic RunLoop uses — keeping job status derived from its
// steps (see DeriveJobStatus) and recording job-level failure on error.
func executeStepManually(job *models.PipelineJob, stepName models.StepName, config *models.ProjectConfig, logger *lib.Logger, rerun bool, clean bool, lookup *services.LookupFile) error {
	if clean {
		if err := cleanStepOutput(job, stepName, config); err != nil {
			return err
		}
	} else if err := resetCompletedStep(job, stepName, config, rerun); err != nil {
		return err
	}

	ctx, err := newManualStepContext(job, stepName, config, logger, lookup)
	if err != nil {
		return err
	}

	if err := pipeline.RunStep(stepName, ctx); err != nil {
		failed := pipeline.FailJob(job, err.Error())
		if saveErr := pipeline.UpdateJob(config.JobsDir, failed); saveErr != nil {
			logger.Error("Failed to save job state", "error", saveErr)
		}
		return fmt.Errorf("%s step failed: %w", stepName, err)
	}

	return settleJobStatus(job, config)
}

// resetCompletedStep prepares the re-run of a completed step. A completed step is
// terminal for the transition gate, so without a re-run it is refused before
// anything runs and the job state stays untouched. With a re-run, the step and every
// later step go back to pending, because a re-run invalidates the output that later
// steps used. The job is saved now so that `pipeline status` shows the re-run.
func resetCompletedStep(job *models.PipelineJob, stepName models.StepName, config *models.ProjectConfig, rerun bool) error {
	if s, ok := models.GetStepByName(*job, stepName); !ok || s.Status != models.StepStatusCompleted {
		return nil
	}
	if err := refuseCompletedStep(*job, stepName, rerun); err != nil {
		return err
	}
	*job = models.ResetStepAndDownstream(*job, stepName)
	*job = models.UpdateJobStatus(*job, models.JobStatusInProgress)
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}
	return nil
}

// newManualStepContext builds the step context. An import step must match the
// input type of the job and takes the manual HTTP client. Other steps build their
// own client and ignore ctx.HTTPClient.
func newManualStepContext(job *models.PipelineJob, stepName models.StepName, config *models.ProjectConfig, logger *lib.Logger, lookup *services.LookupFile) (*pipeline.StepContext, error) {
	ctx := &pipeline.StepContext{
		Job:          job,
		Layout:       jobLayout(config, job),
		Logger:       logger,
		ShowProgress: true,
		Lookup:       lookup,
	}
	if !isImportStep(stepName) {
		return ctx, nil
	}
	if err := validateImportStepMatchesInput(job, stepName); err != nil {
		return nil, err
	}
	ctx.HTTPClient = services.NewHTTPClient(30*time.Second, job.Config.Retry, job.Config.TLS, logger)
	return ctx, nil
}

// settleJobStatus derives the job status from its steps. Finishing the last step
// completes the job. A job left mid-pipeline stays in_progress on disk, and
// EffectiveJobStatus shows it as stopped because no process runs it.
func settleJobStatus(job *models.PipelineJob, config *models.ProjectConfig) error {
	derived := models.DeriveJobStatus(*job)
	*job = models.UpdateJobStatus(*job, derived)
	if derived == models.JobStatusCompleted {
		job.CurrentStep = ""
	}
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}
	return nil
}

// isImportStep reports whether the step is one of the three import variants.
func isImportStep(stepName models.StepName) bool {
	switch stepName {
	case models.StepTorchImport, models.StepLocalImport, models.StepHttpImport:
		return true
	default:
		return false
	}
}

// validateImportStepMatchesInput rejects a manual --step import request whose
// step cannot handle the job's input type (e.g. http_import for a local job). It
// shares models.ImportStepAcceptsInputType with the RunLoop guard and job
// creation so all three paths agree on the mapping.
func validateImportStepMatchesInput(job *models.PipelineJob, stepName models.StepName) error {
	if !models.ImportStepAcceptsInputType(stepName, job.InputType) {
		return fmt.Errorf("import step %q does not accept input type %q (accepts %v)", stepName, job.InputType, models.AcceptedInputTypes(stepName))
	}
	return nil
}
