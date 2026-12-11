package testhelpers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
)

const CancelTestTORCHJobID = "torch-job-7"

// PersistTORCHExtractionJob writes a job whose torch step waits for the TORCH
// job CancelTestTORCHJobID on the server at baseURL.
func PersistTORCHExtractionJob(t *testing.T, baseURL string) *models.PipelineJob {
	t.Helper()
	job := SeamJobWithSteps(t, []models.StepName{models.StepTorchImport, models.StepDIMP}, nil)
	job.InputType = models.InputTypeCRTDL
	job.Steps[0] = models.StartStep(job.Steps[0])
	job.Config.Services.TORCH = models.TORCHConfig{BaseURL: baseURL}
	job.TORCHExtractionURL = baseURL + "/fhir/__status/" + CancelTestTORCHJobID
	job.TORCHJobID = CancelTestTORCHJobID
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	return job
}
