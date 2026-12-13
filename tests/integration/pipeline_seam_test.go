package integration

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestRunLoop_CompletesAllSteps(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Result: pipeline.StepResult{FilesProcessed: 1}}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP, Result: pipeline.StepResult{FilesProcessed: 2}}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})

	final, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.NoError(t, err)
	assert.Equal(t, models.JobStatusCompleted, final.Status)
	assert.Equal(t, "", final.CurrentStep)
	assert.Equal(t, 1, imp.Calls)
	assert.Equal(t, 1, dimp.Calls)
}

func TestRunLoop_StepFailureFailsJob(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Err: errors.New("import boom")}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})

	final, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Equal(t, models.JobStatusFailed, final.Status)
	assert.Equal(t, 0, dimp.Calls, "dimp must not run after import fails")
}

func TestRunLoop_PauseStopsWithoutFailing(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Err: pipeline.ErrPaused}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})

	final, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.ErrorIs(t, err, pipeline.ErrPaused)
	assert.Equal(t, models.JobStatusWaiting, final.Status, "pause must not fail the job")
	s, _ := models.GetStepByName(*final, models.StepLocalImport)
	assert.Equal(t, models.StepStatusWaiting, s.Status)
	assert.Equal(t, 0, dimp.Calls)

	// A paused job has no live process, so the persisted status must say waiting.
	reloaded, loadErr := pipeline.LoadJob(job.Config.JobsDir, job.JobID)
	require.NoError(t, loadErr)
	assert.Equal(t, models.JobStatusWaiting, reloaded.Status)
}

func TestRunLoop_UnknownStepErrors(t *testing.T) {
	// Registry resolves nothing, so the current step is unknown.
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{})

	final, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown step")
	assert.Equal(t, models.JobStatusInProgress, final.Status)
}

func TestRunLoop_StepFailedLogReportsRetryable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"transient", &services.ServiceError{Service: "test", StatusCode: 503, ErrorType: models.ErrorTypeTransient}, "retryable true"},
		{"non-transient", errors.New("boom"), "retryable false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Err: tc.err}
			job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{models.StepLocalImport: imp})
			var logs bytes.Buffer

			_, err := pipeline.RunLoop(job, lib.NewLoggerWithWriter(lib.LogLevelError, &logs), pipeline.RunOptions{})

			require.Error(t, err)
			assert.Contains(t, logs.String(), "Step failed")
			assert.Contains(t, logs.String(), tc.want)
		})
	}
}

func TestRunLoop_IllegalTransitionSurfacesError(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})
	// Pre-complete the current step: completed is terminal, so entering
	// in_progress is illegal and runStep must reject it before invoking Run.
	cur, _ := models.GetStepByName(*job, models.StepLocalImport)
	*job = models.ReplaceStep(*job, models.CompleteStep(cur, 1, 1))

	final, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "transition")
	assert.Equal(t, models.JobStatusFailed, final.Status)
	assert.Equal(t, 0, imp.Calls, "Run must not be invoked when the transition is illegal")
}

func TestRunLoop_FailedJobSaveErrorIsLogged(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Err: errors.New("boom")}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})
	testhelpers.FailSaveOnNth(t, 1) // the failed-job save is the first save attempt
	var logs bytes.Buffer

	final, err := pipeline.RunLoop(job, lib.NewLoggerWithWriter(lib.LogLevelError, &logs), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom", "the original step error still propagates")
	assert.Equal(t, models.JobStatusFailed, final.Status, "job is failed even if saving that state fails")
	assert.Contains(t, logs.String(), "Failed to save failed job state")
}

func TestRunLoop_FailedJobSaveSuccessIsNotLoggedAsError(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport, Err: errors.New("boom")}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{models.StepLocalImport: imp})
	var logs bytes.Buffer

	_, err := pipeline.RunLoop(job, lib.NewLoggerWithWriter(lib.LogLevelError, &logs), pipeline.RunOptions{})

	require.Error(t, err)
	assert.NotContains(t, logs.String(), "Failed to save failed job state")
}

func TestRunLoop_PostStepSaveErrorSurfaces(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})
	testhelpers.FailSaveOnNth(t, 1) // the post-step save is the first save attempt

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save job state")
}

func TestRunLoop_CompletionSaveErrorSurfaces(t *testing.T) {
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamJobWithSteps(t, []models.StepName{models.StepDIMP},
		map[models.StepName]pipeline.Step{models.StepDIMP: dimp})
	testhelpers.FailSaveOnNth(t, 2) // post-step save succeeds; the completion save (2nd) fails

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save job state")
}

func TestRunLoop_PostAdvanceSaveErrorSurfaces(t *testing.T) {
	imp := &testhelpers.SeamFakeStep{Step: models.StepLocalImport}
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: imp,
		models.StepDIMP:        dimp,
	})
	testhelpers.FailSaveOnNth(t, 2) // post-step save succeeds; the post-advance save (2nd) fails

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to save job state")
}

func TestRunLoop_AdvanceErrorSurfaces(t *testing.T) {
	// A pipeline with no import step: the first step completes, but advancing to
	// send fails its "import" prerequisite, and RunLoop surfaces that error.
	first := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	send := &testhelpers.SeamFakeStep{Step: models.StepSend}
	job := testhelpers.SeamJobWithSteps(t, []models.StepName{models.StepDIMP, models.StepSend},
		map[models.StepName]pipeline.Step{models.StepDIMP: first, models.StepSend: send})

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to advance to next step")
	assert.Equal(t, 0, send.Calls, "send must not run when the advance fails")
}

func TestRunStep_RunsRegisteredStepThroughLifecycle(t *testing.T) {
	dimp := &testhelpers.SeamFakeStep{Step: models.StepDIMP, Result: pipeline.StepResult{FilesProcessed: 3}}
	job := testhelpers.SeamJobWithSteps(t, []models.StepName{models.StepDIMP},
		map[models.StepName]pipeline.Step{models.StepDIMP: dimp})

	err := pipeline.RunStep(models.StepDIMP, &pipeline.StepContext{
		Job: job, Layout: services.NewJobLayoutForDir(t.TempDir(), nil), Logger: testhelpers.SeamLogger(),
	})

	require.NoError(t, err)
	assert.Equal(t, 1, dimp.Calls, "the registered step must run once")
	s, ok := models.GetStepByName(*job, models.StepDIMP)
	require.True(t, ok)
	assert.Equal(t, models.StepStatusCompleted, s.Status, "RunStep drives the full lifecycle to completion")
}

func TestRunStep_UnknownStepErrors(t *testing.T) {
	job := testhelpers.SeamJobWithSteps(t, []models.StepName{models.StepDIMP},
		map[models.StepName]pipeline.Step{models.StepDIMP: &testhelpers.SeamFakeStep{Step: models.StepDIMP}})

	err := pipeline.RunStep(models.StepName("bogus"), &pipeline.StepContext{
		Job: job, Layout: services.NewJobLayoutForDir(t.TempDir(), nil), Logger: testhelpers.SeamLogger(),
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown step")
}

func TestStepFor_ResolvesEveryDefaultStep(t *testing.T) {
	// Override then reset to exercise both SetStepRegistryForTesting and ResetStepRegistry.
	pipeline.SetStepRegistryForTesting(func(models.StepName) (pipeline.Step, bool) { return nil, false })
	pipeline.ResetStepRegistry()

	names := []models.StepName{
		models.StepTorchImport, models.StepLocalImport, models.StepHttpImport,
		models.StepDIMP, models.StepValidation, models.StepFlattening,
		models.StepSend, models.StepWait,
	}
	for _, n := range names {
		s, ok := pipeline.StepFor(n)
		require.True(t, ok, "expected registry entry for %s", n)
		assert.Equal(t, n, s.Name(), "registered step should report its own name")
	}
}

func TestStepFor_UnknownStep(t *testing.T) {
	pipeline.ResetStepRegistry()
	_, ok := pipeline.StepFor(models.StepName("bogus"))
	assert.False(t, ok)
}

func TestStepFor_OverrideForTesting(t *testing.T) {
	fake := &testhelpers.SeamFakeStep{Step: models.StepDIMP}
	pipeline.SetStepRegistryForTesting(func(models.StepName) (pipeline.Step, bool) { return fake, true })
	defer pipeline.ResetStepRegistry()

	s, ok := pipeline.StepFor(models.StepDIMP)
	require.True(t, ok)
	assert.Same(t, fake, s)
}
