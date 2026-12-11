package testhelpers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// SeamFakeStep is a pipeline.Step whose behavior is fully controlled by the test.
// It lets the orchestration loop and runStep lifecycle be exercised through the
// public Step seam, with no real services.
type SeamFakeStep struct {
	Step   models.StepName
	Result pipeline.StepResult
	Err    error
	Calls  int
}

func (f *SeamFakeStep) Name() models.StepName { return f.Step }

func (f *SeamFakeStep) Run(_ *pipeline.StepContext) (pipeline.StepResult, error) {
	f.Calls++
	return f.Result, f.Err
}

// SeamLoopJob builds a persisted [local_import, dimp] job positioned at its first
// step and registers the given fake steps for the duration of the test.
func SeamLoopJob(t *testing.T, fakes map[models.StepName]pipeline.Step) *models.PipelineJob {
	t.Helper()
	return SeamJobWithSteps(t, []models.StepName{models.StepLocalImport, models.StepDIMP}, fakes)
}

// SeamJobWithSteps builds a persisted job over the given enabled steps, positioned
// at the first, and registers the given fake steps for the duration of the test.
func SeamJobWithSteps(t *testing.T, steps []models.StepName, fakes map[models.StepName]pipeline.Step) *models.PipelineJob {
	t.Helper()
	jobsDir := t.TempDir()
	jobID := "550e8400-e29b-41d4-a716-446655440000"
	require.NoError(t, os.MkdirAll(filepath.Join(jobsDir, jobID), 0755))

	job := &models.PipelineJob{
		JobID:       jobID,
		InputSource: "/tmp/x",
		InputType:   models.InputTypeLocal,
		Status:      models.JobStatusInProgress,
		CurrentStep: string(steps[0]),
		Steps:       models.InitializeSteps(steps),
		Config: models.ProjectConfig{
			JobsDir:  jobsDir,
			Pipeline: models.PipelineConfig{EnabledSteps: steps},
		},
	}

	pipeline.SetStepRegistryForTesting(func(n models.StepName) (pipeline.Step, bool) {
		s, ok := fakes[n]
		return s, ok
	})
	t.Cleanup(pipeline.ResetStepRegistry)
	return job
}

func SeamLogger() *lib.Logger { return lib.NewLogger(lib.LogLevelError) }

// FailSaveOnNth injects a StateFileOpsProvider that lets the first n-1 job saves
// succeed and fails the nth, so a specific UpdateJob call in RunLoop can be driven
// to error. The provider is restored on test cleanup.
func FailSaveOnNth(t *testing.T, n int) {
	t.Helper()
	original := services.StateFileOpsProvider
	t.Cleanup(func() { services.StateFileOpsProvider = original })
	services.StateFileOpsProvider = &CountingStateFileOps{
		FailOnNth: n,
		FailErr:   errors.New("simulated write failure"),
	}
}
