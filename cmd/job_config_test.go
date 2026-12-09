package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// fullConfigBody sets many keys of every section, as aether.example.yaml does,
// for a pipeline that needs no service.
const fullConfigBody = `pipeline:
  enabled_steps:
    - local_import
services:
  torch:
    base_url: "http://torch.example.org:8080"
    auth:
      username: "torch-user"
      password: "torch-password"
    extraction_timeout: PT45M
    polling_interval: PT7S
    max_polling_interval: PT40S
    file_ready_retries: 12
    file_ready_interval: PT11S
    download_stall_timeout: PT2M
    request_timeout: PT90S
  dimp:
    url: "http://dimp.example.org:32861"
    bundle_split_threshold_mb: 12
    timeout: 45s
    auth:
      username: "dimp-user"
      password: "dimp-password"
      api_key: "dimp-key"
      api_key_header: "x-dimp-key"
  crtdl_preprocessing:
    enabled: false
    enrichments:
      - group_reference: "https://example.org/StructureDefinition/Patient"
        create_if_not_exists:
          group_name: "Patient"
        attributes_to_add:
          - attribute_ref: "Patient.identifier:Pseudonym"
            must_have: true
            linked_groups: []
  flattening:
    service_url: "http://flattener.example.org:8000"
    lookup_path: "/path/to/flatten-lookup.json"
    formats:
      - csv
    timeout: PT20M
    batch_size_mb: 250
    max_attempts: 3
  send:
    send_as: "transfer_load"
    url: "https://fhir.example.org"
    batch_size: 50
    dump_failed_requests: true
    auth:
      username: "send-user"
      password: "send-password"
      api_key: "send-key"
    transfer:
      project_identifier: "MII-PROJECT"
      organization_identifier: "org.example.de"
    s3:
      region: "eu-central-1"
      bucket: "bucket"
      access_key_id: "key-id"
      secret_access_key: "key-secret"
      use_path_style: true
      timeout: PT15M
  validation:
    url: "http://validator.example.org/fhir"
    max_concurrent_requests: 2
    bundle_chunk_size_mb: 5
    timeout: 4m
    fail_on_error: false
retry:
  max_attempts: 3
  initial_backoff_ms: 500
  max_backoff_ms: 9000
tls:
  insecure_skip_verify: true
compression:
  enabled: false
  level: "best"
`

func TestJobConfigSnapshot_AgreesWithTheFileThatStartedTheJob(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)

	job, err := services.LoadJobState(jobsDir, jobID)
	require.NoError(t, err)
	config, err := services.LoadConfig(configPath)
	require.NoError(t, err)

	assert.Empty(t, models.DiffConfigKeys(job.Config, *config))
}

func TestRunJobRun_RunsWithoutApplyConfigWhenTheFileIsUnchanged(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	runStepFlags(t, "local_import", false)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

// startPendingJob starts a job with the pipeline and sets its local_import step
// back to pending, so that a run is not refused as a re-run.
func startPendingJob(t *testing.T, pipelineYAML string) (string, string, string) {
	t.Helper()
	configPath, jobsDir, jobID := startJobFor(t, pipelineYAML)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	return configPath, jobsDir, jobID
}

// editConfigFile replaces old with next in the config file.
func editConfigFile(t *testing.T, configPath, old, next string) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.Contains(t, string(data), old)
	require.NoError(t, os.WriteFile(configPath, []byte(strings.Replace(string(data), old, next, 1)), 0o644))
}

// appendToConfigFile adds text to the end of the config file.
func appendToConfigFile(t *testing.T, configPath, text string) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(configPath, append(data, []byte("\n"+text)...), 0o644))
}

func readState(t *testing.T, jobsDir, jobID string) []byte {
	t.Helper()
	data, err := os.ReadFile(services.GetStateFilePath(jobsDir, jobID))
	require.NoError(t, err)
	return data
}

func TestRunJobRun_RefusesChangedFileWithoutApplyConfigAndNamesKeysOnly(t *testing.T) {
	configPath, jobsDir, jobID := startPendingJob(t, fullConfigBody)
	editConfigFile(t, configPath, "dimp-password", "new-dimp-secret")
	editConfigFile(t, configPath, "MII-PROJECT", "NEW-PROJECT")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.dimp.auth.password, services.send.transfer.project_identifier")
	assert.Contains(t, err.Error(), "--apply-config")
	assert.NotContains(t, err.Error(), "--force")
	for _, value := range []string{"dimp-password", "new-dimp-secret", "MII-PROJECT", "NEW-PROJECT"} {
		assert.NotContains(t, err.Error(), value)
	}
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestRunJobRun_NamesKeyThatOnlyAnEnvironmentVariableChanges(t *testing.T) {
	configPath, jobsDir, jobID := startPendingJob(t, fullConfigBody)
	t.Setenv("AETHER_SERVICES_SEND_BATCH_SIZE", "77")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.send.batch_size")
	assert.NotContains(t, err.Error(), "77")
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

// echoDIMP returns a DIMP stub that echoes each resource and counts the
// requests that it gets.
func echoDIMP(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var resource map[string]any
		_ = json.NewDecoder(r.Body).Decode(&resource)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resource)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func dimpPipelineYAML(dimpURL string) string {
	return "pipeline:\n  enabled_steps:\n    - local_import\n    - dimp\nservices:\n  dimp:\n    url: " + dimpURL + "\n"
}

// startDIMPJob starts a job with local_import and dimp against the DIMP stub
// and sets the dimp step back to pending.
func startDIMPJob(t *testing.T, dimpURL string) (string, string, string) {
	t.Helper()
	configPath, jobsDir, jobID := startJobFor(t, dimpPipelineYAML(dimpURL))
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		job.Status = models.JobStatusInProgress
		job.CurrentStep = string(models.StepDIMP)
		setStepStatus(job, models.StepDIMP, models.StepStatusPending)
	})
	return configPath, jobsDir, jobID
}

func TestRunJobRun_ForceRunsTheStepWithTheConfigFileAndKeepsItInTheJob(t *testing.T) {
	oldDIMP, oldRequests := echoDIMP(t)
	newDIMP, newRequests := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, oldDIMP.URL)
	editConfigFile(t, configPath, oldDIMP.URL, newDIMP.URL)
	oldBefore := oldRequests.Load()
	// A preflight or a step that reads the old URL now fails.
	oldDIMP.Close()
	runStepFlags(t, "dimp", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.Equal(t, oldBefore, oldRequests.Load())
	assert.Positive(t, newRequests.Load())
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, newDIMP.URL, job.Config.Services.DIMP.URL)
}

func applyConfigFlags(t *testing.T, apply bool) {
	t.Helper()
	old := applyConfigFlag
	t.Cleanup(func() { applyConfigFlag = old })
	applyConfigFlag = apply
}

func TestRunJobRun_ApplyConfigRunsTheStepWithTheConfigFileAndKeepsItInTheJob(t *testing.T) {
	oldDIMP, oldRequests := echoDIMP(t)
	newDIMP, newRequests := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, oldDIMP.URL)
	editConfigFile(t, configPath, oldDIMP.URL, newDIMP.URL)
	oldBefore := oldRequests.Load()
	oldDIMP.Close()
	runStepFlags(t, "dimp", false)
	applyConfigFlags(t, true)
	var out bytes.Buffer
	jobRunCmd.SetOut(&out)
	t.Cleanup(func() { jobRunCmd.SetOut(nil) })

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.Equal(t, oldBefore, oldRequests.Load())
	assert.Positive(t, newRequests.Load())
	assert.Contains(t, out.String(), "services.dimp.url")
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, newDIMP.URL, job.Config.Services.DIMP.URL)
}

func TestRunJobRun_ApplyConfigRefusesCompletedStepWithoutCleanAndKeepsTheStateFile(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)
	editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", false)
	applyConfigFlags(t, true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --clean to delete its output and run it again")
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestRunJobRun_ApplyConfigWithCleanAppliesTheFileAndRunsACompletedStep(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)
	editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
	stale := writeJobFile(t, jobsDir, jobID, "import", "extra.ndjson")
	runStepFlags(t, "local_import", false)
	applyConfigFlags(t, true)
	cleanFlags(t, true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.NoFileExists(t, stale)
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, 8, job.Config.Retry.MaxAttempts)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunJobRun_ForceAloneAppliesTheConfigAndRunsACompletedStepWithoutOutput(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)
	require.NoError(t, os.RemoveAll(filepath.Join(jobsDir, jobID, "import")))
	editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
	runStepFlags(t, "local_import", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, 8, job.Config.Retry.MaxAttempts)
	hasOutput, err := lib.DirHasEntries(filepath.Join(jobsDir, jobID, "import"))
	require.NoError(t, err)
	assert.True(t, hasOutput, "the step ran")
}

func TestRunJobRun_ForceReplacesTheConfigOfTheJobForEveryStepStatus(t *testing.T) {
	for _, status := range []models.StepStatus{models.StepStatusPending, models.StepStatusFailed, models.StepStatusCompleted} {
		t.Run(string(status), func(t *testing.T) {
			configPath, jobsDir, jobID := startPendingJob(t, fullConfigBody)
			rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
				setStepStatus(job, models.StepLocalImport, status)
			})
			editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
			runStepFlags(t, "local_import", true)
			cleanFlags(t, status == models.StepStatusCompleted)

			require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

			job, err := pipeline.LoadJob(jobsDir, jobID)
			require.NoError(t, err)
			assert.Equal(t, 8, job.Config.Retry.MaxAttempts)
		})
	}
}

func TestRunJobRun_AcceptsStateFileThatLacksKeysWithDefaultValues(t *testing.T) {
	configPath, jobsDir, jobID := startPendingJob(t, localImportOnlyConfig)
	statePath := services.GetStateFilePath(jobsDir, jobID)
	var state map[string]any
	require.NoError(t, json.Unmarshal(readState(t, jobsDir, jobID), &state))
	config := state["config"].(map[string]any)
	delete(config["services"].(map[string]any)["dimp"].(map[string]any), "timeout")
	delete(config, "compression")
	data, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(statePath, data, 0o644))
	runStepFlags(t, "local_import", false)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunJobRun_UsesTheJobsDirThatLoadedTheJob(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			configPath, jobsDir, jobID := startPendingJob(t, localImportOnlyConfig)
			movedDir := filepath.Join(t.TempDir(), "moved-jobs")
			require.NoError(t, os.CopyFS(movedDir, os.DirFS(jobsDir)))
			editConfigFile(t, configPath, jobsDir, movedDir)
			before := readState(t, jobsDir, jobID)
			runStepFlags(t, "local_import", force)

			require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

			assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
			job, err := pipeline.LoadJob(movedDir, jobID)
			require.NoError(t, err)
			assert.Equal(t, models.JobStatusCompleted, job.Status)
			assert.Equal(t, movedDir, job.Config.JobsDir)
		})
	}
}

func TestRunJobRun_AcceptsStoredJobsDirThatDiffersInSpelling(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			configPath, jobsDir, jobID := startPendingJob(t, localImportOnlyConfig)
			rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) { job.Config.JobsDir = "jobs" })
			runStepFlags(t, "local_import", force)

			require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

			job, err := pipeline.LoadJob(jobsDir, jobID)
			require.NoError(t, err)
			assert.Equal(t, models.JobStatusCompleted, job.Status)
			assert.Equal(t, jobsDir, job.Config.JobsDir)
		})
	}
}

func TestRunJobRun_RefusesEnabledStepsThatDifferFromTheStepsOfTheJob(t *testing.T) {
	cases := []struct {
		name, jobPipeline, from, to string
	}{
		{"added step", localImportOnlyConfig, "    - local_import\n", "    - local_import\n    - wait\n"},
		{"removed step", localImportWaitConfig, "    - local_import\n    - wait\n", "    - local_import\n"},
	}
	for _, tc := range cases {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s force=%t", tc.name, force), func(t *testing.T) {
				configPath, jobsDir, jobID := startPendingJob(t, tc.jobPipeline)
				editConfigFile(t, configPath, tc.from, tc.to)
				before := readState(t, jobsDir, jobID)
				runStepFlags(t, "local_import", force)

				err := runJobRun(jobRunCmd, []string{configPath, jobID})

				require.Error(t, err)
				assert.Contains(t, err.Error(), "pipeline.enabled_steps of the config file does not agree with the steps of the job")
				assert.NotContains(t, err.Error(), "--force")
				assert.NotContains(t, err.Error(), "--apply-config")
				assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
			})
		}
	}
}

// startPendingJobWithDirFlag starts a job whose import directory comes from
// --dir and sets its local_import step back to pending. The config file sets
// no directory. It returns the config path, the jobs directory, the job ID and
// the directory.
func startPendingJobWithDirFlag(t *testing.T) (string, string, string, string) {
	t.Helper()
	dir := writeImportDir(t)
	startFlags(t, dir, "", false)
	configPath, jobsDir := writeStartConfig(t, localImportOnlyConfig)
	require.NoError(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}))
	jobID := loadOnlyJob(t, jobsDir).JobID
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	return configPath, jobsDir, jobID, dir
}

func TestRunJobRun_AcceptsDirFlagValueThatTheFileDoesNotSet(t *testing.T) {
	configPath, jobsDir, jobID, _ := startPendingJobWithDirFlag(t)
	runStepFlags(t, "local_import", false)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunJobRun_ForceKeepsDirFlagValueThatTheFileDoesNotSet(t *testing.T) {
	configPath, jobsDir, jobID, dir := startPendingJobWithDirFlag(t)
	appendToConfigFile(t, configPath, "retry:\n  max_attempts: 8\n")
	runStepFlags(t, "local_import", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, dir, job.Config.Services.LocalImport.Dir)
	assert.Equal(t, 8, job.Config.Retry.MaxAttempts)
}

func TestRunJobRun_NamesDirKeyWhenTheFileSetsAnotherDirectory(t *testing.T) {
	configPath, _, jobID, _ := startPendingJobWithDirFlag(t)
	appendToConfigFile(t, configPath, "services:\n  local_import:\n    dir: \""+writeImportDir(t)+"\"\n")
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.local_import.dir")
}

func TestRunJobRun_ForceAppliesDirOfTheFileOverTheDirFlagValue(t *testing.T) {
	configPath, jobsDir, jobID, _ := startPendingJobWithDirFlag(t)
	fileDir := writeImportDir(t)
	appendToConfigFile(t, configPath, "services:\n  local_import:\n    dir: \""+fileDir+"\"\n")
	runStepFlags(t, "local_import", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, fileDir, job.Config.Services.LocalImport.Dir)
}

// startPendingJobWithFileDir starts a job whose import directory comes from
// the config file and sets its local_import step back to pending. It returns
// the config path, the jobs directory, the job ID and the directory.
func startPendingJobWithFileDir(t *testing.T) (string, string, string, string) {
	t.Helper()
	dir := writeImportDir(t)
	configPath, jobsDir, jobID := startJobWithFileDir(t, dir)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		reopenJob(job)
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	return configPath, jobsDir, jobID, dir
}

func startJobWithFileDir(t *testing.T, dir string) (string, string, string) {
	t.Helper()
	startFlags(t, "", "", false)
	configPath, jobsDir := writeStartConfig(t, localImportOnlyConfig+fileDirYAML(dir))
	require.NoError(t, runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}))
	return configPath, jobsDir, loadOnlyJob(t, jobsDir).JobID
}

func fileDirYAML(dir string) string {
	return "services:\n  local_import:\n    dir: \"" + dir + "\"\n"
}

func TestRunJobRun_NamesDirKeyThatWasRemovedFromTheFile(t *testing.T) {
	configPath, _, jobID, dir := startPendingJobWithFileDir(t)
	editConfigFile(t, configPath, fileDirYAML(dir), "")
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.local_import.dir")
}

// runJobRunCapturing runs the job run command and returns what it writes to
// its output.
func runJobRunCapturing(t *testing.T, configPath, jobID string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	jobRunCmd.SetOut(&out)
	t.Cleanup(func() { jobRunCmd.SetOut(nil) })
	err := runJobRun(jobRunCmd, []string{configPath, jobID})
	return out.String(), err
}

func TestRunJobRun_ForceEmptiesDirKeyThatWasRemovedFromTheFile(t *testing.T) {
	configPath, jobsDir, jobID, dir := startPendingJobWithFileDir(t)
	editConfigFile(t, configPath, fileDirYAML(dir), "")
	runStepFlags(t, "local_import", true)

	// The step cannot run without a directory; the job keeps the config anyway.
	_ = runJobRun(jobRunCmd, []string{configPath, jobID})

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Empty(t, job.Config.Services.LocalImport.Dir)
}

func TestRunJobRun_KeepsStoredDirAndSaysSoForJobWithoutStartFlagRecord(t *testing.T) {
	configPath, jobsDir, jobID, dir := startPendingJobWithDirFlag(t)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) { job.StartFlags = nil })
	runStepFlags(t, "local_import", false)

	out, err := runJobRunCapturing(t, configPath, jobID)

	require.NoError(t, err)
	assert.Contains(t, out, "services.local_import.dir")
	assert.NotContains(t, out, "services.dimp.anonymization_config")
	assert.NotContains(t, out, dir)
}

func TestRunJobRun_SaysNothingAboutStartFlagsForJobWithRecord(t *testing.T) {
	configPath, _, jobID, _ := startPendingJobWithDirFlag(t)
	runStepFlags(t, "local_import", false)

	out, err := runJobRunCapturing(t, configPath, jobID)

	require.NoError(t, err)
	assert.NotContains(t, out, "start flags")
}

func TestRunJobRun_NamesDirKeyThatWasRemovedAfterForceAppliedTheFileValue(t *testing.T) {
	configPath, jobsDir, jobID, _ := startPendingJobWithDirFlag(t)
	fileYAML := fileDirYAML(writeImportDir(t))
	appendToConfigFile(t, configPath, fileYAML)
	runStepFlags(t, "local_import", true)
	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	require.NotNil(t, job.StartFlags)
	assert.Empty(t, job.StartFlags.LocalImportDir)
	editConfigFile(t, configPath, fileYAML, "")
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepLocalImport, models.StepStatusPending)
	})
	runStepFlags(t, "local_import", false)

	err = runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.local_import.dir")
}

func TestPipelineStart_RecordsTheStartFlagsInTheJob(t *testing.T) {
	_, jobsDir, jobID, dir := startPendingJobWithDirFlag(t)

	job, err := pipeline.LoadJob(jobsDir, jobID)

	require.NoError(t, err)
	require.NotNil(t, job.StartFlags)
	assert.Equal(t, dir, job.StartFlags.LocalImportDir)
	assert.Empty(t, job.StartFlags.AnonymizationConfig)
}

func TestPipelineStart_RecordsEmptyStartFlagsWhenTheFileGivesTheValues(t *testing.T) {
	_, jobsDir, jobID, _ := startPendingJobWithFileDir(t)

	job, err := pipeline.LoadJob(jobsDir, jobID)

	require.NoError(t, err)
	require.NotNil(t, job.StartFlags)
	assert.Equal(t, models.StartFlags{}, *job.StartFlags)
}

func TestRunJobRun_ForceNamesTheKeysThatItReplacesButNoValues(t *testing.T) {
	configPath, _, jobID := startPendingJob(t, fullConfigBody)
	editConfigFile(t, configPath, "dimp-password", "new-dimp-secret")
	runStepFlags(t, "local_import", true)

	out, err := runJobRunCapturing(t, configPath, jobID)

	require.NoError(t, err)
	assert.Contains(t, out, "services.dimp.auth.password")
	assert.NotContains(t, out, "new-dimp-secret")
	assert.NotContains(t, out, "dimp-password\"")
}

func TestRunJobRun_NamesTheStepsOfTheJobWhenEnabledStepsDiffer(t *testing.T) {
	configPath, _, jobID := startPendingJob(t, localImportWaitConfig)
	editConfigFile(t, configPath, "    - local_import\n    - wait\n", "    - local_import\n")
	runStepFlags(t, "local_import", false)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "The job has the steps local_import, wait, in this order")
	assert.Contains(t, err.Error(), "The config file enables local_import.")
}

// changeJobBeforeLock changes the job after job run first loads it and before
// job run takes the job lock, as another process can do.
func changeJobBeforeLock(t *testing.T, jobsDir, jobID string, change func(*models.PipelineJob)) {
	t.Helper()
	acquire := acquireJobLock
	t.Cleanup(func() { acquireJobLock = acquire })
	acquireJobLock = func(dir, id string, logger *lib.Logger) (*services.JobLock, error) {
		rewriteJob(t, jobsDir, jobID, change)
		return acquire(dir, id, logger)
	}
}

func TestRunJobRun_ForceKeepsAChangeThatAnotherProcessMadeBeforeTheLock(t *testing.T) {
	configPath, jobsDir, jobID := startPendingJob(t, fullConfigBody)
	editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
	changeJobBeforeLock(t, jobsDir, jobID, func(job *models.PipelineJob) { job.CancelledTORCHJobID = "torch-job-7" })
	runStepFlags(t, "local_import", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, "torch-job-7", job.CancelledTORCHJobID)
	assert.Equal(t, 8, job.Config.Retry.MaxAttempts)
}

func TestRunJobRun_ForceKeepsAStepStatusThatAnotherProcessSavedBeforeTheLock(t *testing.T) {
	configPath, jobsDir, jobID := startPendingJob(t, localImportWaitConfig)
	changeJobBeforeLock(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
	})
	runStepFlags(t, "local_import", true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	wait, ok := models.GetStepByName(*job, models.StepWait)
	require.True(t, ok)
	assert.Equal(t, models.StepStatusCompleted, wait.Status)
}

func TestKeepStartFlagValues(t *testing.T) {
	stored := models.DefaultConfig()
	stored.Services.LocalImport.Dir = "/stored/dir"
	stored.Services.DIMP.AnonymizationConfig = "/stored/anonymization.yaml"
	stored.Services.DIMP.URL = "http://stored.example.org"
	flags := models.StartFlags{LocalImportDir: "/stored/dir", AnonymizationConfig: "/stored/anonymization.yaml"}
	newJob := func(record *models.StartFlags) *models.PipelineJob {
		return &models.PipelineJob{Config: stored, StartFlags: record}
	}

	t.Run("fills empty values from the recorded flags", func(t *testing.T) {
		config := models.DefaultConfig()
		var out bytes.Buffer

		keepStartFlagValues(&out, &config, newJob(&flags))

		assert.Equal(t, "/stored/dir", config.Services.LocalImport.Dir)
		assert.Equal(t, "/stored/anonymization.yaml", config.Services.DIMP.AnonymizationConfig)
		assert.Empty(t, config.Services.DIMP.URL)
		assert.Empty(t, out.String())
	})

	t.Run("does not fill a value that the record lacks", func(t *testing.T) {
		config := models.DefaultConfig()
		var out bytes.Buffer

		keepStartFlagValues(&out, &config, newJob(&models.StartFlags{}))

		assert.Empty(t, config.Services.LocalImport.Dir)
		assert.Empty(t, config.Services.DIMP.AnonymizationConfig)
		assert.Empty(t, out.String())
	})

	t.Run("keeps values of the file", func(t *testing.T) {
		config := models.DefaultConfig()
		config.Services.LocalImport.Dir = "/file/dir"
		config.Services.DIMP.AnonymizationConfig = "/file/anonymization.yaml"

		keepStartFlagValues(&bytes.Buffer{}, &config, newJob(&flags))

		assert.Equal(t, "/file/dir", config.Services.LocalImport.Dir)
		assert.Equal(t, "/file/anonymization.yaml", config.Services.DIMP.AnonymizationConfig)
	})

	t.Run("keeps the stored values of a job without record and names the keys", func(t *testing.T) {
		config := models.DefaultConfig()
		var out bytes.Buffer

		keepStartFlagValues(&out, &config, newJob(nil))

		assert.Equal(t, "/stored/dir", config.Services.LocalImport.Dir)
		assert.Equal(t, "/stored/anonymization.yaml", config.Services.DIMP.AnonymizationConfig)
		assert.Contains(t, out.String(), "services.local_import.dir")
		assert.Contains(t, out.String(), "services.dimp.anonymization_config")
		assert.NotContains(t, out.String(), "/stored/")
	})

	t.Run("says nothing when a job without record has no stored value", func(t *testing.T) {
		config := models.DefaultConfig()
		var out bytes.Buffer
		job := &models.PipelineJob{Config: models.DefaultConfig()}

		keepStartFlagValues(&out, &config, job)

		assert.Empty(t, out.String())
	})
}
