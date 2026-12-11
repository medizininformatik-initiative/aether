package testhelpers

import (
	"testing"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func NewImportJob(t *testing.T, step models.StepName, inputType models.InputType, source string) *models.PipelineJob {
	t.Helper()
	return &models.PipelineJob{
		JobID:       "22222222-2222-2222-2222-222222222222",
		InputSource: source,
		InputType:   inputType,
		CurrentStep: string(step),
		Status:      models.JobStatusPending,
		Steps:       models.InitializeSteps([]models.StepName{step}),
		Config: models.ProjectConfig{
			JobsDir:  t.TempDir(),
			Pipeline: models.PipelineConfig{EnabledSteps: []models.StepName{step}},
			Retry:    models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1},
		},
	}
}
