package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/preflight"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

var (
	noProgress          bool
	localImportDir      string // CLI flag for local import directory override
	allowHTTPCRTDL      bool   // deprecated CLI flag with no effect
	anonymizationConfig string // CLI flag for the DIMP anonymization YAML override
	cohortFile          string // CLI flag for the file with the patient IDs to extract
)

// pipelineCmd represents the pipeline command group
var pipelineCmd = &cobra.Command{
	Use:   "pipeline",
	Short: "Manage pipeline execution",
	Long: `Manage Data Use Process (DUP) pipeline execution.

Available subcommands:
  start   - Start a new pipeline job
  status  - Check pipeline job status
  continue - Resume a failed/paused pipeline job`,
}

// pipelineStartCmd represents the pipeline start command
var pipelineStartCmd = &cobra.Command{
	Use:   "start <config> <crtdl> [input]",
	Short: "Start a new pipeline job",
	Long: `Start a new Data Use Process pipeline job.

Arguments:
  <config>  Path to aether.yaml (required, first positional)
  <crtdl>   CRTDL JSON file (required, second positional)
  [input]   Optional input source for the enabled import step:
              • omitted (torch_import): CRTDL is submitted to TORCH
              • omitted (local_import): data dir is read from --dir or config
              • local directory path (local_import): files imported from disk
              • HTTP(S) URL (http_import): single NDJSON file downloaded
              • TORCH result URL (torch_import): auto-detected when the URL
                contains /fhir/extraction/ or /fhir/result/; extraction is
                skipped and results are polled directly

When http_import is enabled, aether prints a warning: the HTTP data possibly
does not agree with the CRTDL query.

--anonymization-config gives the anonymization YAML that aether sends to DIMP
with each request. It overrides services.dimp.anonymization_config. Without a
path, DIMP uses its own anonymization file.

--cohort-file gives a text file with one patient ID in each line: an ID or
Patient/<id>. aether sends the IDs to TORCH with the CRTDL, and TORCH extracts
only these patients instead of selecting a cohort from the CRTDL. The first
import step must be torch, and the input must not be a TORCH result URL.
Blank lines are ignored. The start stops if the file has no ID, a line of a
different form, or an ID two times. The job directory keeps a copy of the
file, thus each new submit of the job sends the same patients.

Examples:
  # Extract data using CRTDL query via TORCH
  aether pipeline start aether.yaml crtdl.json

  # Local import with CRTDL for flattening (data dir from config)
  aether pipeline start aether.yaml crtdl.json

  # Local import with CRTDL (data dir as positional)
  aether pipeline start aether.yaml crtdl.json /path/to/fhir/data

  # Local import with CRTDL (data dir via flag)
  aether pipeline start aether.yaml crtdl.json --dir /path/to/fhir/data

  # HTTP import piped through flattening
  aether pipeline start aether.yaml crtdl.json https://example.com/fhir/Patient.ndjson

  # Direct TORCH URL (skip extraction, poll and download results)
  aether pipeline start aether.yaml crtdl.json \
      "https://torch.example.com/fhir/extraction/result-123"

  # Extract only the patients of a cohort file via TORCH
  aether pipeline start aether.yaml crtdl.json --cohort-file patients.txt

  # Send an anonymization YAML to DIMP with each request
  aether pipeline start aether.yaml crtdl.json \
      --anonymization-config anonymization.yaml

  # Start without progress indicators
  aether pipeline start aether.yaml crtdl.json --no-progress`,
	Args: cobra.RangeArgs(2, 3),
	RunE: runPipelineStart,
}

// pipelineStatusCmd represents the pipeline status command
var pipelineStatusCmd = &cobra.Command{
	Use:   "status <config> <job-id>",
	Short: "Check pipeline job status",
	Long: `Display the current status of a pipeline job.

Arguments:
  <config>  Path to aether.yaml (required, first positional)
  <job-id>  Pipeline job ID (required, second positional)

Shows:
  • Job ID and current status
  • Current step being executed
  • Progress for each step (files processed, errors, retries)
  • Total files and data processed
  • Error messages if job failed

The status command is designed for quick checks (<2s response time).
Use 'watch' for continuous monitoring:
  watch -n 5 aether pipeline status aether.yaml <job-id>

Examples:
  # Check job status
  aether pipeline status aether.yaml abc-123-def

  # Continuous monitoring (every 5 seconds)
  watch -n 5 aether pipeline status aether.yaml abc-123-def`,
	Args: cobra.ExactArgs(2),
	RunE: runPipelineStatus,
}

// pipelineContinueCmd represents the pipeline continue command
var pipelineContinueCmd = &cobra.Command{
	Use:   "continue <config> <job-id>",
	Short: "Resume a pipeline job",
	Long: `Resume pipeline execution from the next enabled step.

Arguments:
  <config>  Path to aether.yaml (required, first positional)
  <job-id>  Pipeline job ID (required, second positional)

This command is useful for:
  • Resuming after terminal close (session-independent)
  • Continuing after fixing errors
  • Restarting failed jobs
  • Recovering from service downtime

The pipeline will resume from the next enabled step based on your configuration.
If the current step is incomplete, it will retry that step.

Common Scenarios:

  1. Resume after closing terminal:
     Terminal closed mid-pipeline? Just run continue:
       aether pipeline continue aether.yaml <job-id>

  2. Retry after fixing transient error:
     Service was down and retries exhausted? Fix the issue, then:
       aether pipeline continue aether.yaml <job-id>

  3. Continue after manual data correction:
     Fixed malformed FHIR data? Resume processing:
       aether pipeline continue aether.yaml <job-id>

Examples:
  # Resume a paused job
  aether pipeline continue aether.yaml abc-123-def

  # Check status first, then resume
  aether pipeline status aether.yaml abc-123-def
  aether pipeline continue aether.yaml abc-123-def

  # Resume without progress indicators
  aether pipeline continue aether.yaml abc-123-def --no-progress`,
	Args: cobra.ExactArgs(2),
	RunE: runPipelineContinue,
}

func init() {
	rootCmd.AddCommand(pipelineCmd)
	pipelineCmd.AddCommand(pipelineStartCmd)
	pipelineCmd.AddCommand(pipelineStatusCmd)
	pipelineCmd.AddCommand(pipelineContinueCmd)

	pipelineStartCmd.Flags().BoolVar(&noProgress, "no-progress", false, "Disable progress indicators")
	pipelineStartCmd.Flags().StringVar(&localImportDir, "dir", "", "Directory for local import (overrides config)")
	pipelineStartCmd.Flags().BoolVar(&allowHTTPCRTDL, "allow-http-crtdl", false, "Deprecated: has no effect")
	_ = pipelineStartCmd.Flags().MarkHidden("allow-http-crtdl")
	pipelineStartCmd.Flags().StringVar(&anonymizationConfig, "anonymization-config", "", "Anonymization YAML sent to DIMP with each request (overrides config)")
	pipelineStartCmd.Flags().StringVar(&cohortFile, "cohort-file", "", "Text file with patient IDs, one per line; TORCH extracts only these patients")

	pipelineContinueCmd.Flags().BoolVar(&noProgress, "no-progress", false, "Disable progress indicators")
}

// commandLogLevel gives the console log level that --verbose selects.
func commandLogLevel() lib.LogLevel {
	if verbose {
		return lib.LogLevelDebug
	}
	return lib.LogLevelInfo
}

func runPipelineStart(cmd *cobra.Command, args []string) error {
	// Positional contract: <config> <crtdl> [input]. The third positional, if
	// supplied, is the input source for the enabled import step.
	crtdlPath := args[1]
	inputSource := optionalArg(args, 2)

	config, err := prepareStartConfig(args[0], crtdlPath, inputSource)
	if err != nil {
		return err
	}
	cohort, err := readStartCohort(config, inputSource)
	if err != nil {
		return err
	}
	warnHTTPImport(os.Stdout, config)

	logger := lib.NewLogger(commandLogLevel())
	defer func() { _ = logger.Close() }()

	res, err := preflight.Run(preflight.ForStart(*config, crtdlPath))
	if err != nil {
		// The report can explain the failure, and no job.log exists yet.
		preflight.LogLookupReport(res.Lookup, logger)
		return err
	}
	warnUnattendedExtractions(os.Stdout, config.JobsDir, args[0], logger)

	job, err := createStartJob(config, crtdlPath, inputSource, cohort, logger)
	if err != nil {
		return err
	}
	// The lookup report is logged after job.log is attached, so job.log
	// keeps the locations also without --verbose.
	preflight.LogLookupReport(res.Lookup, logger)
	return runStartJob(config, job, logger, res.Lookup)
}

// warnUnattendedExtractions warns about each stopped job whose TORCH job can
// still run. It never fails the start: a job list that cannot be read gives a log
// warning only.
func warnUnattendedExtractions(out io.Writer, jobsDir, cfgPath string, logger *lib.Logger) {
	unattended, err := pipeline.UnattendedExtractions(jobsDir)
	if err != nil {
		logger.Warn("Could not check for stopped jobs with a TORCH job", "error", err)
		return
	}
	for _, job := range unattended {
		_, _ = fmt.Fprintf(out, "Warning: job %s is stopped, but its TORCH job %s can still run on the TORCH server.\n", job.JobID, job.TORCHJobID)
		_, _ = fmt.Fprintf(out, "  Continue it with: aether pipeline continue %s %s\n", cfgPath, job.JobID)
		_, _ = fmt.Fprintf(out, "  Cancel it with:   aether job stop %s %s\n", cfgPath, job.JobID)
	}
}

func optionalArg(args []string, index int) string {
	if len(args) > index {
		return args[index]
	}
	return ""
}

// prepareStartConfig loads the configuration, applies the command flags and
// checks that the arguments agree with the enabled import step.
func prepareStartConfig(cfgPath, crtdlPath, inputSource string) (*models.ProjectConfig, error) {
	if err := checkCRTDLArgument(crtdlPath); err != nil {
		return nil, err
	}

	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load configuration: %w", err)
	}

	applyStartFlags(config)

	if err := validateStartSources(config, inputSource); err != nil {
		return nil, err
	}
	return config, nil
}

// readStartCohort reads and checks the file of the --cohort-file flag, so that
// a bad file stops the start before a job exists. It returns nil without the
// flag. The flag has an effect only when the job submits the CRTDL to TORCH.
func readStartCohort(config *models.ProjectConfig, inputSource string) ([]byte, error) {
	if cohortFile == "" {
		return nil, nil
	}
	if !pipeline.SubmitsCRTDLToTORCH(config.Pipeline.EnabledSteps, inputSource) {
		return nil, fmt.Errorf("--cohort-file requires a job that submits the CRTDL to TORCH: the first enabled import step must be torch and the input must not be a TORCH result URL")
	}
	content, err := os.ReadFile(cohortFile)
	if err != nil {
		return nil, fmt.Errorf("invalid --cohort-file: %w", err)
	}
	if _, err := services.ParseCohort(content); err != nil {
		return nil, fmt.Errorf("invalid --cohort-file %s: %w", cohortFile, err)
	}
	return content, nil
}

func checkCRTDLArgument(crtdlPath string) error {
	t, err := lib.DetectInputType(crtdlPath)
	if err != nil {
		return fmt.Errorf("invalid CRTDL argument %q: %w", crtdlPath, err)
	}
	if t != models.InputTypeCRTDL {
		return fmt.Errorf("second argument must be a CRTDL file, got %s: %q", t, crtdlPath)
	}
	return nil
}

// Each key that this function sets needs a copy in keepStartFlagValues.
func applyStartFlags(config *models.ProjectConfig) {
	if localImportDir != "" {
		config.Services.LocalImport.Dir = localImportDir
	}

	// The job keeps the resolved config, so `pipeline continue` sends the same
	// anonymization YAML without the flag.
	if anonymizationConfig != "" {
		config.Services.DIMP.AnonymizationConfig = anonymizationConfig
	}
}

// keepStartFlagValues copies the values that the start flags --dir and
// --anonymization-config gave the job into config, when the config file sets no
// value for them. A later command has no flag, so without this copy the config
// file would erase the value of the flag. A value that came from the config
// file is not copied: removing it from the file is a difference.
//
// A job without a record of its start flags cannot tell the two cases apart. It
// keeps the stored value, because dropping an anonymization config silently is
// the harmful direction, and it tells that to out.
func keepStartFlagValues(out io.Writer, config *models.ProjectConfig, job *models.PipelineJob) {
	flags, recorded := startFlagsOf(job)
	keepStartFlagValue(out, "services.local_import.dir", &config.Services.LocalImport.Dir, flags.LocalImportDir, recorded)
	keepStartFlagValue(out, "services.dimp.anonymization_config", &config.Services.DIMP.AnonymizationConfig, flags.AnonymizationConfig, recorded)
}

func startFlagsOf(job *models.PipelineJob) (models.StartFlags, bool) {
	if job.StartFlags != nil {
		return *job.StartFlags, true
	}
	return models.StartFlags{
		LocalImportDir:      job.Config.Services.LocalImport.Dir,
		AnonymizationConfig: job.Config.Services.DIMP.AnonymizationConfig,
	}, false
}

func keepStartFlagValue(out io.Writer, key string, fileValue *string, flagValue string, recorded bool) {
	if *fileValue != "" || flagValue == "" {
		return
	}
	*fileValue = flagValue
	if !recorded {
		_, _ = fmt.Fprintf(out, "Note: the job has no record of its start flags; keeping the stored value of %s because the config file sets none\n", key)
	}
}

func validateStartSources(config *models.ProjectConfig, inputSource string) error {
	if err := validateLocalImportSource(config, inputSource); err != nil {
		return err
	}
	return nil
}

// warnHTTPImport warns each time http_import is enabled, because the HTTP data
// is not the result of the CRTDL query. It also says that the hidden
// --allow-http-crtdl flag has no effect.
func warnHTTPImport(out io.Writer, config *models.ProjectConfig) {
	if !config.Pipeline.IsStepEnabled(models.StepHttpImport) {
		return
	}
	_, _ = fmt.Fprintln(out, "Warning: the data from the HTTP endpoint possibly does not agree with the CRTDL.")
	if allowHTTPCRTDL {
		_, _ = fmt.Fprintln(out, "Note: --allow-http-crtdl is deprecated and has no effect. Remove it.")
	}
}

func validateLocalImportSource(config *models.ProjectConfig, inputSource string) error {
	if !config.Pipeline.IsStepEnabled(models.StepLocalImport) || config.Pipeline.IsStepEnabled(models.StepTorchImport) {
		return nil
	}
	if config.Services.LocalImport.Dir != "" || inputSource != "" {
		return nil
	}
	return fmt.Errorf("local_import step enabled but no directory specified\n\nProvide directory via:\n  1. Positional: aether pipeline start <config> <crtdl> /path/to/data\n  2. --dir flag: aether pipeline start <config> <crtdl> --dir /path/to/data\n  3. Config file: services.local_import.dir in aether.yaml")
}

func createStartJob(config *models.ProjectConfig, crtdlPath, inputSource string, cohort []byte, logger *lib.Logger) (*models.PipelineJob, error) {
	// Attach job.log before CreateJob so its diagnostics are captured too. The
	// caller owns this side effect and closes the logger.
	jobID := models.GenerateJobID()
	jobDir := services.GetJobDir(config.JobsDir, jobID)
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create job directory: %w", err)
	}
	if err := logger.AttachJobLogFile(services.GetJobLogFilePath(config.JobsDir, jobID)); err != nil {
		return nil, fmt.Errorf("failed to attach job log file: %w", err)
	}

	logger.Info("Creating new pipeline job", "crtdl", crtdlPath, "input", inputSource, "localImportDir", config.Services.LocalImport.Dir)
	flags := models.StartFlags{LocalImportDir: localImportDir, AnonymizationConfig: anonymizationConfig}
	opts := []pipeline.JobOption{pipeline.WithStartFlags(flags)}
	if cohort != nil {
		opts = append(opts, pipeline.WithCohort(cohort))
	}
	job, err := pipeline.CreateJob(jobID, inputSource, crtdlPath, *config, logger, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create job: %w", err)
	}

	lib.LogJobCreated(logger, job.JobID, inputSource)

	fmt.Printf("✓ Created pipeline job: %s\n", job.JobID)
	fmt.Printf("  Input: %s\n", inputSource)
	fmt.Printf("  Type: %s\n", job.InputType)
	fmt.Printf("\n")
	return job, nil
}

// runStartJob holds the job lock and runs the job until it completes, pauses
// or fails.
func runStartJob(config *models.ProjectConfig, job *models.PipelineJob, logger *lib.Logger, lookup *services.LookupFile) error {
	stopRequested := services.NewStopRequestCheck(config.JobsDir, job.JobID)
	lock, err := services.AcquireJobLock(config.JobsDir, job.JobID, logger)
	if err != nil {
		return fmt.Errorf("cannot start pipeline: %w\n\nAnother process may be working on this job", err)
	}
	defer releaseJobLock(lock, logger)

	startedJob := pipeline.StartJob(job)

	if err := pipeline.UpdateJob(config.JobsDir, startedJob); err != nil {
		return fmt.Errorf("failed to update job state: %w", err)
	}

	defer installStopTriggers(config.JobsDir, job.JobID, stopRequested, logger)()

	fmt.Printf("Starting %s step...\n", startedJob.CurrentStep)

	final, err := pipeline.RunLoop(startedJob, logger, pipeline.RunOptions{NoProgress: noProgress, Lookup: lookup})
	if err != nil {
		if errors.Is(err, pipeline.ErrPaused) {
			return nil // Paused at a wait step; RunLoop persisted the state.
		}
		return err // RunLoop already marked the job failed and saved it.
	}

	fmt.Printf("\n✓ Pipeline completed successfully\n")
	fmt.Printf("Job ID: %s\n", final.JobID)
	return nil
}

func runPipelineStatus(cmd *cobra.Command, args []string) error {
	cfgPath := args[0]
	jobID := args[1]

	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	job, err := pipeline.LoadJob(config.JobsDir, jobID)
	if err != nil {
		return fmt.Errorf("failed to load job: %w", err)
	}

	// Report the status the user sees elsewhere: an in_progress job that no
	// process holds is stopped, and the text names the cause. This is display
	// only; the state file keeps its value.
	resolved := services.ResolveJobStatus(config.JobsDir, *job)
	fmt.Println(pipeline.GetJobSummary(job, resolved.Status, resolved.Text))

	fmt.Println("Steps:")
	for _, step := range job.Steps {
		fmt.Println(formatStepLine(step))
	}

	return nil
}

// formatStepLine returns the status line of one step.
func formatStepLine(step models.PipelineStep) string {
	line := fmt.Sprintf("  %s %-20s - %s", getStatusSymbol(step.Status), step.Name, step.Status)

	if step.Status == models.StepStatusCompleted || step.Status == models.StepStatusInProgress {
		line += fmt.Sprintf(" (%d files", step.FilesProcessed)
		if step.BytesProcessed > 0 {
			line += ", " + formatBytes(step.BytesProcessed)
		}
		line += ")"
	}

	line += stepProgressSuffix(step)

	if step.LastError != nil {
		line += "\n    Error: " + step.LastError.Message
	}
	return line
}

// stepProgressSuffix returns the in-step progress for the status line, or ""
// when the step is not running or reports no progress.
func stepProgressSuffix(step models.PipelineStep) string {
	if step.Status != models.StepStatusInProgress || step.Progress == nil {
		return ""
	}
	return " — " + step.Progress.Message
}

func runPipelineContinue(cmd *cobra.Command, args []string) error {
	cfgPath := args[0]
	jobID := args[1]

	config, err := services.LoadConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	logger := lib.NewLogger(commandLogLevel())
	defer func() { _ = logger.Close() }()

	_, done, err := loadJobToContinue(config, jobID)
	if err != nil || done {
		return err
	}

	stopRequested := services.NewStopRequestCheck(config.JobsDir, jobID)
	lock, err := acquireJobLock(config.JobsDir, jobID, logger)
	if err != nil {
		return fmt.Errorf("cannot continue pipeline: %w\n\nAnother process may be working on this job. Wait for it to complete or check its status with 'pipeline status'", err)
	}
	defer releaseJobLock(lock, logger)

	job, err := reloadAndFinishPendingClean(config, jobID)
	if err != nil {
		return err
	}

	job, lookup, done, err := preflightAndResume(config, job, logger)
	if err != nil || done {
		return err
	}

	fmt.Printf("\nResuming pipeline execution...\n")

	defer installStopTriggers(config.JobsDir, jobID, stopRequested, logger)()

	return runLoopAndReport(job, logger, lookup)
}

// reloadAndFinishPendingClean loads the job again with the lock held, because
// another process can change it until the lock is held, and completes a
// deletion that an earlier --clean run did not finish.
func reloadAndFinishPendingClean(config *models.ProjectConfig, jobID string) (*models.PipelineJob, error) {
	job, err := pipeline.LoadJob(config.JobsDir, jobID)
	if err != nil {
		return nil, fmt.Errorf("failed to load job: %w", err)
	}
	if err := finishPendingClean(job, config); err != nil {
		return nil, err
	}
	return job, nil
}

// preflightAndResume runs the preflight of the job and then resumes its
// current step. It returns the lookup file that the preflight loaded.
func preflightAndResume(config *models.ProjectConfig, job *models.PipelineJob, logger *lib.Logger) (*models.PipelineJob, *services.LookupFile, bool, error) {
	lookup, err := runJobPreflight(config.JobsDir, job.JobID, preflight.ForJob(*job), logger)
	if err != nil {
		return job, nil, false, err
	}
	job, done, err := resumeJobStep(config, job, logger)
	return job, lookup, done, err
}

// runJobPreflight attaches the job.log of the job to the logger and runs the
// preflight. It returns the lookup file that the preflight loaded, or nil when
// the preflight fails. Call it only with the job lock held, because it writes
// to the job.log.
func runJobPreflight(jobsDir string, jobID string, in preflight.Input, logger *lib.Logger) (*services.LookupFile, error) {
	if err := logger.AttachJobLogFile(services.GetJobLogFilePath(jobsDir, jobID)); err != nil {
		return nil, fmt.Errorf("failed to attach job log file: %w", err)
	}
	res, err := preflight.Run(in)
	// The report goes to job.log also when a check fails.
	preflight.LogLookupReport(res.Lookup, logger)
	if err != nil {
		return nil, err
	}
	return res.Lookup, nil
}

func releaseJobLock(lock *services.JobLock, logger *lib.Logger) {
	if err := lock.Release(); err != nil {
		logger.Error("Failed to release job lock", "error", err)
	}
}

// loadJobToContinue loads the job. done is true when the job is already
// completed.
func loadJobToContinue(config *models.ProjectConfig, jobID string) (job *models.PipelineJob, done bool, err error) {
	fmt.Printf("Loading job %s...\n", jobID)
	job, err = pipeline.LoadJob(config.JobsDir, jobID)
	if err != nil {
		return nil, false, fmt.Errorf("failed to load job: %w", err)
	}

	if job.Status == models.JobStatusCompleted {
		fmt.Println("✓ Job already completed")
		return job, true, nil
	}

	fmt.Printf("Current status: %s\n", services.EffectiveJobStatusText(config.JobsDir, *job))
	fmt.Printf("Current step: %s\n", job.CurrentStep)
	return job, false, nil
}

// resumeJobStep prepares the job for RunLoop. With the lock held it repairs the
// CRTDL state and, if the current step is completed, advances to the next step.
// done is true when no step is left and the job is complete.
func resumeJobStep(config *models.ProjectConfig, job *models.PipelineJob, logger *lib.Logger) (resumed *models.PipelineJob, done bool, err error) {
	// Idempotent — reconciles state if the original `pipeline start` crashed
	// between writing the prepared CRTDL and persisting the new CRTDLPath.
	if err := pipeline.PrepareCRTDL(job, logger); err != nil {
		return nil, false, fmt.Errorf("failed to prepare CRTDL: %w", err)
	}
	if err := pipeline.UpdateJob(config.JobsDir, job); err != nil {
		return nil, false, fmt.Errorf("failed to save job state: %w", err)
	}

	currentStepName := models.StepName(job.CurrentStep)
	currentStep, found := models.GetStepByName(*job, currentStepName)
	if !found {
		return nil, false, fmt.Errorf("current step %s not found in job", currentStepName)
	}

	// Every status except completed (pending/in_progress/failed/waiting) resumes
	// in place — RunLoop's transition guard and the idempotent wait step handle each.
	if currentStep.Status != models.StepStatusCompleted {
		fmt.Printf("Resuming incomplete step: %s (status: %s)\n", currentStepName, currentStep.Status)
		return job, false, nil
	}
	return advanceCompletedStep(config, job, currentStepName)
}

func advanceCompletedStep(config *models.ProjectConfig, job *models.PipelineJob, currentStepName models.StepName) (*models.PipelineJob, bool, error) {
	nextStepName := job.Config.Pipeline.GetNextStep(currentStepName)
	if nextStepName == "" {
		fmt.Println("All steps completed, marking job as complete...")
		completedJob := pipeline.CompleteJob(job)
		if err := pipeline.UpdateJob(config.JobsDir, completedJob); err != nil {
			return nil, false, fmt.Errorf("failed to update job: %w", err)
		}
		fmt.Println("✓ Job completed successfully")
		return completedJob, true, nil
	}

	fmt.Printf("Current step '%s' is completed, advancing to next step: %s\n", currentStepName, nextStepName)
	advancedJob, err := pipeline.AdvanceToNextStep(job)
	if err != nil {
		return nil, false, fmt.Errorf("failed to advance to next step: %w", err)
	}
	if err := pipeline.UpdateJob(config.JobsDir, advancedJob); err != nil {
		return nil, false, fmt.Errorf("failed to save job state: %w", err)
	}
	return advancedJob, false, nil
}

func runLoopAndReport(job *models.PipelineJob, logger *lib.Logger, lookup *services.LookupFile) error {
	final, err := pipeline.RunLoop(job, logger, pipeline.RunOptions{NoProgress: noProgress, Lookup: lookup})
	if err != nil {
		if errors.Is(err, pipeline.ErrPaused) {
			return nil // Still paused at a wait step; RunLoop persisted the state.
		}
		return err // RunLoop already marked the job failed and saved it.
	}

	fmt.Printf("\n✓ Pipeline completed successfully\n")
	fmt.Printf("Job ID: %s\n", final.JobID)
	return nil
}

func getStatusSymbol(status models.StepStatus) string {
	switch status {
	case models.StepStatusCompleted:
		return "✓"
	case models.StepStatusInProgress:
		return "→"
	case models.StepStatusFailed:
		return "✗"
	case models.StepStatusWaiting:
		return "‖"
	case models.StepStatusPending:
		return " "
	default:
		return " "
	}
}

func formatBytes(bytes int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
	)

	if bytes >= GB {
		return fmt.Sprintf("%.2f GB", float64(bytes)/GB)
	} else if bytes >= MB {
		return fmt.Sprintf("%.2f MB", float64(bytes)/MB)
	} else if bytes >= KB {
		return fmt.Sprintf("%.2f KB", float64(bytes)/KB)
	}
	return fmt.Sprintf("%d B", bytes)
}
