package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

const (
	localImportOnlyConfig = "pipeline:\n  enabled_steps:\n    - local_import\n"
	localImportWaitConfig = "pipeline:\n  enabled_steps:\n    - local_import\n    - wait\n"
)

// startJobFor runs `pipeline start` for the pipeline and returns the config
// path, the jobs directory and the ID of the job.
func startJobFor(t *testing.T, pipelineYAML string) (string, string, string) {
	t.Helper()
	startFlags(t, "", "", false)
	configPath, jobsDir := writeStartConfig(t, pipelineYAML)
	require.NoError(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture, writeImportDir(t)}))
	return configPath, jobsDir, loadOnlyJob(t, jobsDir).JobID
}

func rewriteJob(t *testing.T, jobsDir, jobID string, change func(*models.PipelineJob)) {
	t.Helper()
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	change(job)
	require.NoError(t, pipeline.UpdateJob(jobsDir, job))
}

func setStepStatus(job *models.PipelineJob, name models.StepName, status models.StepStatus) {
	for i := range job.Steps {
		if job.Steps[i].Name == name {
			job.Steps[i].Status = status
		}
	}
}

func reopenJob(job *models.PipelineJob) {
	job.Status = models.JobStatusInProgress
	job.CurrentStep = string(models.StepLocalImport)
}

func lockJob(t *testing.T, jobsDir, jobID string) {
	t.Helper()
	lock, err := services.AcquireJobLock(jobsDir, jobID, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })
}

func TestRunPipelineContinue_ReportsMissingConfig(t *testing.T) {
	err := runPipelineContinue(pipelineContinueCmd, []string{"/nonexistent/aether.yaml", "job"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load configuration")
}

func TestRunPipelineContinue_ReportsUnknownJob(t *testing.T) {
	startFlags(t, "", "", false)
	configPath, _ := writeStartConfig(t, localImportOnlyConfig)

	err := runPipelineContinue(pipelineContinueCmd, []string{configPath, "absent"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load job")
}

func TestRunPipelineContinue_LeavesCompletedJobAlone(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunPipelineContinue_RefusesJobThatAnotherProcessHolds(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	lockJob(t, jobsDir, jobID)

	err := runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot continue pipeline")
}

func TestRunPipelineContinue_StaysPausedAtWaitStep(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, string(models.StepWait), job.CurrentStep)
	assert.NotEqual(t, models.JobStatusCompleted, job.Status)
}

func TestRunPipelineContinue_AdvancesPastCompletedStep(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) { job.CurrentStep = string(models.StepLocalImport) })

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, string(models.StepWait), job.CurrentStep)
}

func TestRunPipelineContinue_KeepsAChangeThatAnotherProcessSavedBeforeTheLock(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	changeJobBeforeLock(t, jobsDir, jobID, func(job *models.PipelineJob) {
		job.CancelledTORCHJobID = "torch-job-7"
		setStepStatus(job, models.StepWait, models.StepStatusWaiting)
	})

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, "torch-job-7", job.CancelledTORCHJobID)
	wait, ok := models.GetStepByName(*job, models.StepWait)
	require.True(t, ok)
	assert.Equal(t, models.StepStatusWaiting, wait.Status)
}

func TestRunPipelineContinue_CompletesJobWhenNoStepIsLeft(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
	})

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunPipelineContinue_ResumesIncompleteStep(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

// runStepFlags sets the flag variables of `job run` and sets them back to their
// values after the test.
func runStepFlags(t *testing.T, step string, force bool) {
	t.Helper()
	oldStep, oldForce := stepFlag, forceFlag
	t.Cleanup(func() { stepFlag, forceFlag = oldStep, oldForce })
	stepFlag, forceFlag = step, force
}

func TestRunJobRun_RejectsUnknownStepName(t *testing.T) {
	runStepFlags(t, "bogus", false)

	err := runJobRun(jobRunCmd, []string{"aether.yaml", "job"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid step name")
}

func TestRunJobRun_ReportsMissingConfig(t *testing.T) {
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{"/nonexistent/aether.yaml", "job"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load configuration")
}

func TestRunJobRun_RejectsStepThatIsNotEnabled(t *testing.T) {
	runStepFlags(t, "dimp", false)
	configPath, _, jobID := startJobFor(t, localImportOnlyConfig)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not enabled in configuration")
}

func TestRunJobRun_ReportsUnknownJob(t *testing.T) {
	runStepFlags(t, "local_import", false)
	configPath, _ := writeStartConfig(t, localImportOnlyConfig)

	err := runJobRun(jobRunCmd, []string{configPath, "absent"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "job absent does not exist")
}

func TestRunJobRun_RequiresCompletedPrerequisite(t *testing.T) {
	dimp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(dimp.Close)
	startFlags(t, "", "", false)
	configPath, jobsDir := writeStartConfig(t, "pipeline:\n  enabled_steps:\n    - local_import\n    - dimp\nservices:\n  dimp:\n    url: "+dimp.URL+"\n")
	// The DIMP stub gives no valid answer, so the start fails at the dimp step.
	require.Error(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture, writeImportDir(t)}))
	jobID := loadOnlyJob(t, jobsDir).JobID
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	runStepFlags(t, "dimp", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "prerequisite step")
}

func TestRunJobRun_RefusesJobThatAnotherProcessHolds(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	lockJob(t, jobsDir, jobID)
	runStepFlags(t, "local_import", true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot execute step")
}

func TestRunJobRun_RefusesJobThatAnotherProcessHoldsBeforePreflight(t *testing.T) {
	configPath, jobsDir, jobID, _ := startFlatteningJob(t)
	closedURL := closedURLForTest(t)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
		editConfigFile(t, configPath, job.Config.Services.Flattening.ServiceURL, closedURL)
		job.Config.Services.Flattening.ServiceURL = closedURL
		job.Config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 2}
	})
	appendToConfigFile(t, configPath, "retry:\n  max_attempts: 1\n  initial_backoff_ms: 1\n  max_backoff_ms: 2\n")
	lockJob(t, jobsDir, jobID)
	runStepFlags(t, "flattening", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot execute step")
}

func TestRunJobRun_RefusesCompletedStepWithoutCleanOrForce(t *testing.T) {
	configPath, _, jobID := startJobFor(t, localImportOnlyConfig)
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --clean to delete its output and run it again")
}

func TestRunJobRun_RerunsCompletedStepWithForceAndClean(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	runStepFlags(t, "local_import", true)
	cleanFlags(t, true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunPipelineContinue_FailsWhenCRTDLDoesNotMatchLookupBeforeFlattening(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	config := preflightConfig(t, "", models.StepLocalImport)
	useMismatchingLookup(t, config)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		job.Steps = append(job.Steps, models.PipelineStep{Name: models.StepFlattening, Status: models.StepStatusPending})
		job.Config.Pipeline.EnabledSteps = append(job.Config.Pipeline.EnabledSteps, models.StepFlattening)
		job.Config.Services.Flattening.LookupPath = config.Services.Flattening.LookupPath
	})

	err := runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
}

// startFlatteningJob runs `pipeline start` for local_import, wait and flattening
// with a valid lookup file and a flattener that answers. The job pauses at the
// wait step. It returns the config path, the jobs directory, the job ID and the
// lookup file.
func startFlatteningJob(t *testing.T) (string, string, string, string) {
	t.Helper()
	var probes atomic.Int32
	flattener := metadataServer(t, http.StatusOK, &probes)
	lookupPath := preflightConfig(t, flattener.URL, models.StepFlattening).Services.Flattening.LookupPath
	startFlags(t, "", "", false)
	configPath, jobsDir := writeStartConfig(t, "pipeline:\n  enabled_steps:\n    - local_import\n    - wait\n    - flattening\n"+
		"services:\n  flattening:\n    service_url: \""+flattener.URL+"\"\n    lookup_path: \""+lookupPath+"\"\n")
	require.NoError(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture, writeImportDir(t)}))
	return configPath, jobsDir, loadOnlyJob(t, jobsDir).JobID, lookupPath
}

func TestRunJobRun_StopsOnBadLookupFileBeforeFlatteningRuns(t *testing.T) {
	configPath, jobsDir, jobID, lookupPath := startFlatteningJob(t)
	require.NoError(t, os.WriteFile(lookupPath, []byte("not json"), 0o644))
	before, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	runStepFlags(t, "flattening", false)

	err = runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup file check failed")
	after, loadErr := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, loadErr)
	assert.Equal(t, before.Status, after.Status)
	flattening, found := models.GetStepByName(*after, models.StepFlattening)
	require.True(t, found)
	assert.Equal(t, models.StepStatusPending, flattening.Status)
}

func TestRunJobRun_RefusesCompletedStepBeforePreflight(t *testing.T) {
	configPath, jobsDir, jobID, lookupPath := startFlatteningJob(t)
	require.NoError(t, os.WriteFile(lookupPath, []byte("not json"), 0o644))
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
		setStepStatus(job, models.StepFlattening, models.StepStatusCompleted)
	})
	runStepFlags(t, "flattening", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --clean to delete its output and run it again")
}

func TestRunJobRun_RejectsImportStepForOtherInputTypeBeforePreflight(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	torchURL := closedURLForTest(t)
	require.NoError(t, os.WriteFile(configPath, []byte("pipeline:\n  enabled_steps:\n    - local_import\n    - torch\n"+
		"services:\n  torch:\n    base_url: \""+torchURL+"\"\n"+
		"jobs_dir: \""+jobsDir+"\"\n"), 0o644))
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		job.Steps = append(job.Steps, models.PipelineStep{Name: models.StepTorchImport, Status: models.StepStatusPending})
		job.Config.Pipeline.EnabledSteps = append(job.Config.Pipeline.EnabledSteps, models.StepTorchImport)
		job.Config.Services.TORCH.BaseURL = torchURL
		job.InputType = models.InputTypeHTTP
		job.InputSource = "https://example.com/bundle.ndjson"
	})
	runStepFlags(t, "torch", true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not accept input type")
}

func TestRunJobRun_WritesLookupWarningLocationsToJobLog(t *testing.T) {
	configPath, jobsDir, jobID, lookupPath := startFlatteningJob(t)
	verbose = false
	warningLookup, err := os.ReadFile(writeCRTDLParentMismatchLookup(t))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(lookupPath, warningLookup, 0o644))
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
	})
	runStepFlags(t, "flattening", false)

	_ = runJobRun(jobRunCmd, []string{configPath, jobID})

	jobLog, err := os.ReadFile(services.GetJobLogFilePath(jobsDir, jobID))
	require.NoError(t, err)
	assert.Contains(t, string(jobLog), "parent-not-prefix 2")
	assert.Contains(t, string(jobLog), "Condition.other")
}

func TestRunJobRun_RunsStepThatNeedsNoLookupFile(t *testing.T) {
	configPath, jobsDir, jobID, lookupPath := startFlatteningJob(t)
	require.NoError(t, os.Remove(lookupPath))
	runStepFlags(t, "local_import", true)
	cleanFlags(t, true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	localImport, found := models.GetStepByName(*job, models.StepLocalImport)
	require.True(t, found)
	assert.Equal(t, models.StepStatusCompleted, localImport.Status)
}
