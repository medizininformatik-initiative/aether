package cmd

import (
	"bytes"
	"encoding/json"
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
)

// writeJobFile writes a file below the job directory and returns its path.
func writeJobFile(t *testing.T, jobsDir, jobID string, elems ...string) string {
	t.Helper()
	path := filepath.Join(append([]string{jobsDir, jobID}, elems...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("content"), 0o644))
	return path
}

// cleanFlags sets the --clean flag variable of `job run` and sets it back to its
// value after the test.
func cleanFlags(t *testing.T, clean bool) {
	t.Helper()
	old := cleanFlag
	t.Cleanup(func() { cleanFlag = old })
	cleanFlag = clean
}

// echoDIMPPosts is a DIMP stub like echoDIMP. It counts only the POST requests
// that carry a resource, not the requests of the connectivity check.
func echoDIMPPosts(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		var resource map[string]any
		_ = json.NewDecoder(r.Body).Decode(&resource)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resource)
	}))
	t.Cleanup(server.Close)
	return server, &posts
}

// startCompletedFlatteningJob starts a job with the steps local_import, wait and
// flattening, sets the wait and flattening steps to completed, and makes the
// lookup file invalid. A run that reaches the preflight of flattening fails.
func startCompletedFlatteningJob(t *testing.T) (string, string, string) {
	t.Helper()
	configPath, jobsDir, jobID, lookupPath := startFlatteningJob(t)
	require.NoError(t, os.WriteFile(lookupPath, []byte("not json"), 0o644))
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
		setStepStatus(job, models.StepFlattening, models.StepStatusCompleted)
	})
	return configPath, jobsDir, jobID
}

func TestRunJobRun_ForceRefusesCompletedStepThatHasOutputAndNamesClean(t *testing.T) {
	configPath, jobsDir, jobID := startCompletedFlatteningJob(t)
	output := writeJobFile(t, jobsDir, jobID, "csv", "patients.csv")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "flattening", true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--clean")
	assert.Contains(t, err.Error(), filepath.Join(jobsDir, jobID, "csv"))
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
	assert.FileExists(t, output)
}

func TestRunJobRun_ForceRunsCompletedStepWhoseOutputDirectoryHasNoContent(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"empty": func(t *testing.T, dir string) {
			require.NoError(t, os.RemoveAll(dir))
			require.NoError(t, os.MkdirAll(dir, 0o755))
		},
		"missing": func(t *testing.T, dir string) { require.NoError(t, os.RemoveAll(dir)) },
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
			prepare(t, filepath.Join(jobsDir, jobID, "import"))
			runStepFlags(t, "local_import", true)

			require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

			hasOutput, err := lib.DirHasEntries(filepath.Join(jobsDir, jobID, "import"))
			require.NoError(t, err)
			assert.True(t, hasOutput, "the step imports the input files again")
		})
	}
}

func executeJobRun(t *testing.T, configPath, jobID string, flags ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs(append([]string{"job", "run", configPath, jobID, "--step", "local_import"}, flags...))
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		for _, name := range []string{"step", "force", "clean", "apply-config"} {
			flag := jobRunCmd.Flags().Lookup(name)
			require.NoError(t, flag.Value.Set(flag.DefValue))
			flag.Changed = false
		}
	})
	err := rootCmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestJobRunCommand_ForceFlagWarnsOnStderrAndNamesTheNewFlags(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	require.NoError(t, os.RemoveAll(filepath.Join(jobsDir, jobID, "import")))

	stdout, stderr, err := executeJobRun(t, configPath, jobID, "--force")

	require.NoError(t, err)
	assert.Contains(t, stderr, "--force is deprecated")
	assert.Contains(t, stderr, "--apply-config")
	assert.Contains(t, stderr, "--clean")
	assert.NotContains(t, stdout, "deprecated")
}

func TestJobRunCommand_DoesNotWarnWithoutForce(t *testing.T) {
	for _, flags := range [][]string{{}, {"--clean"}, {"--apply-config"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			configPath, _, jobID := startPendingJob(t, localImportOnlyConfig)

			stdout, stderr, err := executeJobRun(t, configPath, jobID, flags...)

			require.NoError(t, err)
			assert.NotContains(t, stderr, "deprecated")
			assert.NotContains(t, stdout, "deprecated")
		})
	}
}

func TestRunJobRun_CleanRefusesWaitDirectoryWithContentAndDeletesNothing(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportWaitConfig)
	waitFile := writeJobFile(t, jobsDir, jobID, "import_wait", "staged.ndjson")
	importFile := writeJobFile(t, jobsDir, jobID, "import", "extra.ndjson")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", true)
	cleanFlags(t, true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(jobsDir, jobID, "import_wait"))
	assert.Contains(t, err.Error(), "--clean does not delete wait directories")
	assert.FileExists(t, waitFile)
	assert.FileExists(t, importFile)
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestJobRunCmd_RegistersCleanFlagThatSetsCleanFlag(t *testing.T) {
	cleanFlags(t, false)
	flag := jobRunCmd.Flags().Lookup("clean")
	require.NotNil(t, flag)

	require.NoError(t, jobRunCmd.Flags().Set("clean", "true"))
	t.Cleanup(func() { _ = jobRunCmd.Flags().Set("clean", "false") })

	assert.True(t, cleanFlag)
	assert.Equal(t, "false", flag.DefValue)
	assert.Contains(t, flag.Usage, "Delete the output of the step and of all later steps")
}

func TestJobRunCmd_RegistersApplyConfigFlagThatSetsApplyConfigFlag(t *testing.T) {
	applyConfigFlags(t, false)
	flag := jobRunCmd.Flags().Lookup("apply-config")
	require.NotNil(t, flag)

	require.NoError(t, jobRunCmd.Flags().Set("apply-config", "true"))
	t.Cleanup(func() { _ = jobRunCmd.Flags().Set("apply-config", "false") })

	assert.True(t, applyConfigFlag)
	assert.Equal(t, "false", flag.DefValue)
}

func TestRunJobRun_CleanWithoutApplyConfigRefusesChangedFileAndDeletesNothing(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, fullConfigBody)
	output := writeJobFile(t, jobsDir, jobID, "import", "extra.ndjson")
	editConfigFile(t, configPath, "max_attempts: 3\n  initial_backoff_ms", "max_attempts: 8\n  initial_backoff_ms")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", false)
	cleanFlags(t, true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--apply-config")
	assert.FileExists(t, output)
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestRunJobRun_CleanRemovesPartialOutputOfAFailedStepAndRunsIt(t *testing.T) {
	dimp, posts := echoDIMPPosts(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	postsBefore := posts.Load()
	partial := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_partial.ndjson")
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepDIMP, models.StepStatusFailed)
		job.Status = models.JobStatusFailed
	})
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.NoFileExists(t, partial)
	assert.Greater(t, posts.Load(), postsBefore, "the step processes the input file again")
	output, err := os.ReadFile(stale)
	require.NoError(t, err)
	assert.NotEqual(t, "content", string(output))
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	step, _ := models.GetStepByName(*job, models.StepDIMP)
	assert.Equal(t, models.StepStatusCompleted, step.Status)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunJobRun_CleanPrintsTheDirectoriesWithContentBeforeItDeletesThem(t *testing.T) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson")
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)

	out := captureStdout(t, func() {
		require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))
	})

	assert.Contains(t, out, "--clean deletes the content of these directories after the preflight checks:\n  "+filepath.Join(jobsDir, jobID, "dimp")+"\n")
	assert.NotContains(t, out, filepath.Join(jobsDir, jobID, "import")+"\n")
}

func TestRunJobRun_CleanPrintsNothingWhenEveryOutputDirectoryIsEmpty(t *testing.T) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	require.NoError(t, os.RemoveAll(filepath.Join(jobsDir, jobID, "dimp")))
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)

	out := captureStdout(t, func() {
		require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))
	})

	assert.NotContains(t, out, "Deleting the content")
}

func TestRunJobRun_WithoutFlagsSkipsInputFilesThatHaveOutputOnAStepThatIsNotCompleted(t *testing.T) {
	dimp, posts := echoDIMPPosts(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	output := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	postsBefore := posts.Load()
	runStepFlags(t, "dimp", false)
	cleanFlags(t, false)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.Equal(t, postsBefore, posts.Load(), "the step sends no input file that has output")
	content, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, "content", string(content), "the step skips the input file that has output")
}

func TestRunJobRun_CleanAloneDeletesTheOutputAndRunsACompletedStep(t *testing.T) {
	configPath, jobsDir, jobID := startJobFor(t, localImportOnlyConfig)
	output := writeJobFile(t, jobsDir, jobID, "import", "extra.ndjson")
	runStepFlags(t, "local_import", false)
	cleanFlags(t, true)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.NoFileExists(t, output)
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
}

func TestRunJobRun_CleanKeepsTheWaitDirectoryThatTheStepReads(t *testing.T) {
	configPath, jobsDir, jobID, _ := startFlatteningJob(t)
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepWait, models.StepStatusCompleted)
	})
	staged := writeJobFile(t, jobsDir, jobID, "import_wait", "staged.ndjson")
	stale := writeJobFile(t, jobsDir, jobID, "csv", "stale.csv")
	runStepFlags(t, "flattening", false)
	cleanFlags(t, true)

	// The step result does not matter here: the clean happens before the step runs.
	_ = runJobRun(jobRunCmd, []string{configPath, jobID})

	assert.FileExists(t, staged)
	assert.NoFileExists(t, stale)
}

func TestRunJobRun_CleanSetsTheStepsToPendingBeforeItDeletes(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete the content of a read-only directory")
	}
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	locked := filepath.Join(jobsDir, jobID, "dimp", "locked")
	writeJobFile(t, jobsDir, jobID, "dimp", "locked", "dimped_patients.ndjson")
	require.NoError(t, os.Chmod(locked, 0o555))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepDIMP, models.StepStatusCompleted)
	})
	runStepFlags(t, "dimp", true)
	cleanFlags(t, true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	job, loadErr := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, loadErr)
	step, _ := models.GetStepByName(*job, models.StepDIMP)
	assert.Equal(t, models.StepStatusPending, step.Status, "a failed clean must not leave the step completed")
}

func TestRunJobRun_ForceRefusesWhenOnlyALaterStepHasOutput(t *testing.T) {
	configPath, jobsDir, jobID, _ := startFlatteningJob(t)
	importDir := filepath.Join(jobsDir, jobID, "import")
	require.NoError(t, lib.RemoveDirContents(importDir))
	stale := writeJobFile(t, jobsDir, jobID, "csv", "stale.csv")
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "local_import", true)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--clean")
	assert.Contains(t, err.Error(), filepath.Join(jobsDir, jobID, "csv"))
	assert.NotContains(t, err.Error(), importDir)
	assert.FileExists(t, stale)
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

// noCountdown makes the --clean countdown of the test a run without a terminal.
func noCountdown(t *testing.T) {
	t.Helper()
	oldTerm, oldTick := cleanIsTerminal, cleanCountdownTick
	t.Cleanup(func() { cleanIsTerminal, cleanCountdownTick = oldTerm, oldTick })
	cleanIsTerminal = func() bool { return false }
	cleanCountdownTick = func(time.Duration) { t.Fatal("the countdown must not wait without a terminal") }
}

// failHalfwayClean runs --force --clean on the completed dimp step of a DIMP job
// with a directory in dimp/ that cannot be emptied. It returns the config path,
// the jobs directory, the job ID and the locked directory.
func failHalfwayClean(t *testing.T, dimpURL string) (string, string, string, string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can delete the content of a read-only directory")
	}
	configPath, jobsDir, jobID := startDIMPJob(t, dimpURL)
	locked := filepath.Join(jobsDir, jobID, "dimp", "locked")
	writeJobFile(t, jobsDir, jobID, "dimp", "locked", "dimped_old.ndjson")
	require.NoError(t, os.Chmod(locked, 0o555))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepDIMP, models.StepStatusCompleted)
	})
	runStepFlags(t, "dimp", true)
	cleanFlags(t, true)
	noCountdown(t)
	require.Error(t, runJobRun(jobRunCmd, []string{configPath, jobID}))
	return configPath, jobsDir, jobID, locked
}

func TestRunJobRun_CleanThatStopsHalfwayRecordsTheDirectoriesToDelete(t *testing.T) {
	dimp, _ := echoDIMP(t)
	_, jobsDir, jobID, _ := failHalfwayClean(t, dimp.URL)

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(jobsDir, jobID, "dimp")}, job.PendingCleanDirs)
}

func TestRunJobRun_CompletesAnOpenCleanBeforeTheStepRuns(t *testing.T) {
	dimp, posts := echoDIMPPosts(t)
	configPath, jobsDir, jobID, locked := failHalfwayClean(t, dimp.URL)
	require.NoError(t, os.Chmod(locked, 0o755))
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	postsBefore := posts.Load()
	runStepFlags(t, "dimp", false)
	cleanFlags(t, false)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	assert.NoDirExists(t, locked)
	assert.Greater(t, posts.Load(), postsBefore, "the step processes the input file again")
	output, err := os.ReadFile(stale)
	require.NoError(t, err)
	assert.NotEqual(t, "content", string(output))
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Empty(t, job.PendingCleanDirs)
}

func TestRunPipelineContinue_CompletesAnOpenCleanBeforeTheStepRuns(t *testing.T) {
	dimp, posts := echoDIMPPosts(t)
	configPath, jobsDir, jobID, locked := failHalfwayClean(t, dimp.URL)
	require.NoError(t, os.Chmod(locked, 0o755))
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	postsBefore := posts.Load()

	require.NoError(t, runPipelineContinue(pipelineContinueCmd, []string{configPath, jobID}))

	assert.NoDirExists(t, locked)
	assert.Greater(t, posts.Load(), postsBefore, "the step processes the input file again")
	output, err := os.ReadFile(stale)
	require.NoError(t, err)
	assert.NotEqual(t, "content", string(output))
	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Empty(t, job.PendingCleanDirs)
}

func TestRunJobRun_CleanLeavesNoOpenDeletion(t *testing.T) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)
	noCountdown(t)

	require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))

	job, err := pipeline.LoadJob(jobsDir, jobID)
	require.NoError(t, err)
	assert.Empty(t, job.PendingCleanDirs)
}

func stopRequests(t *testing.T, alreadyRequested bool) func() {
	t.Helper()
	old := newStopRequestCheck
	t.Cleanup(func() { newStopRequestCheck = old })
	requested := alreadyRequested
	newStopRequestCheck = func(string, string) func() bool { return func() bool { return requested } }
	return func() { requested = true }
}

func TestRunJobRun_CleanStopsWhenAStopIsRequestedDuringTheCountdown(t *testing.T) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepDIMP, models.StepStatusCompleted)
	})
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)
	requestStop := stopRequests(t, false)
	oldTerm, oldTick := cleanIsTerminal, cleanCountdownTick
	t.Cleanup(func() { cleanIsTerminal, cleanCountdownTick = oldTerm, oldTick })
	cleanIsTerminal = func() bool { return true }
	cleanCountdownTick = func(time.Duration) { requestStop() }

	var err error
	captureStdout(t, func() { err = runJobRun(jobRunCmd, []string{configPath, jobID}) })

	require.Error(t, err)
	assert.Contains(t, err.Error(), "aether job stop asked to stop the job before --clean deleted the output")
	assert.FileExists(t, stale)
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestRunJobRun_CleanStopsWhenAStopIsAlreadyRequestedWithoutATerminal(t *testing.T) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
		setStepStatus(job, models.StepDIMP, models.StepStatusCompleted)
	})
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)
	stopRequests(t, true)
	noCountdown(t)

	err := runJobRun(jobRunCmd, []string{configPath, jobID})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "aether job stop asked to stop the job before --clean deleted the output")
	assert.FileExists(t, stale)
	assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)))
}

func TestRunJobRun_CleanCountsDownOnATerminalBeforeItChangesAnything(t *testing.T) {
	cases := map[string]struct{ completed, applyConfig bool }{
		"pending step":                   {false, false},
		"completed step":                 {true, false},
		"completed step with new config": {true, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			countsDownBeforeAnyChange(t, tc.completed, tc.applyConfig)
		})
	}
}

func countsDownBeforeAnyChange(t *testing.T, completed, applyConfig bool) {
	dimp, _ := echoDIMP(t)
	configPath, jobsDir, jobID := startDIMPJob(t, dimp.URL)
	stale := writeJobFile(t, jobsDir, jobID, "dimp", "dimped_patients.ndjson.zst")
	if completed {
		rewriteJob(t, jobsDir, jobID, func(job *models.PipelineJob) {
			setStepStatus(job, models.StepDIMP, models.StepStatusCompleted)
		})
	}
	if applyConfig {
		newDIMP, _ := echoDIMP(t)
		editConfigFile(t, configPath, dimp.URL, newDIMP.URL)
		applyConfigFlags(t, true)
	}
	before := readState(t, jobsDir, jobID)
	runStepFlags(t, "dimp", false)
	cleanFlags(t, true)
	oldTerm, oldTick := cleanIsTerminal, cleanCountdownTick
	t.Cleanup(func() { cleanIsTerminal, cleanCountdownTick = oldTerm, oldTick })
	cleanIsTerminal = func() bool { return true }
	ticks := 0
	cleanCountdownTick = func(time.Duration) {
		ticks++
		assert.Equal(t, string(before), string(readState(t, jobsDir, jobID)), "a Ctrl-C in the countdown leaves the state unchanged")
		assert.FileExists(t, stale, "a Ctrl-C in the countdown leaves the output in place")
	}

	out := captureStdout(t, func() {
		require.NoError(t, runJobRun(jobRunCmd, []string{configPath, jobID}))
	})

	assert.Equal(t, 5, ticks)
	assert.Contains(t, out, "Press Ctrl-C")
}
