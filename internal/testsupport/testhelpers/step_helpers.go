package testhelpers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// RunPipelineStep drives one pipeline step through the exported RunStep seam for
// black-box tests that previously called a per-step Execute*Step wrapper.
func RunPipelineStep(name models.StepName, job *models.PipelineJob, jobDir string, logger *lib.Logger) error {
	return pipeline.RunStep(name, &pipeline.StepContext{Job: job, Layout: services.NewJobLayoutForDir(jobDir, job.Config.Pipeline.EnabledSteps), Logger: logger})
}

// RunImportStep drives the import step through RunStep, selecting the import
// variant from job.CurrentStep and returning the (in-place mutated) job to match
// the shape black-box import tests expect.
func RunImportStep(job *models.PipelineJob, logger *lib.Logger, httpClient *services.HTTPClient, showProgress bool) (*models.PipelineJob, error) {
	err := pipeline.RunStep(models.StepName(job.CurrentStep), &pipeline.StepContext{
		Job:          job,
		Layout:       services.NewJobLayout(job.Config.JobsDir, job.JobID, job.Config.Pipeline.EnabledSteps),
		Logger:       logger,
		HTTPClient:   httpClient,
		ShowProgress: showProgress,
	})
	return job, err
}

// MustStartStep starts the step and fails the test when the start is illegal.
func MustStartStep(t *testing.T, step models.PipelineStep) models.PipelineStep {
	t.Helper()
	started, err := models.StartStep(step)
	require.NoError(t, err)
	return started
}

// StartStepInJob starts the named step of the job in place, as the step runner
// does before it runs the step.
func StartStepInJob(t *testing.T, job *models.PipelineJob, name models.StepName) {
	t.Helper()
	step, found := models.GetStepByName(*job, name)
	require.True(t, found)
	*job = models.ReplaceStep(*job, MustStartStep(t, step))
}
