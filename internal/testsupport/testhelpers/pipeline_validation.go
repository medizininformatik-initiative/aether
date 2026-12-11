package testhelpers

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func CreateValidationTestLogger() *lib.Logger {
	return lib.NewLogger(lib.LogLevelDebug)
}

func BoolPtr(b bool) *bool { return &b }

func CreateValidationTestJob(validationURL string) *models.PipelineJob {
	return &models.PipelineJob{
		JobID:       "test-validation-job",
		InputSource: "/tmp/test-input",
		InputType:   models.InputTypeLocal,
		Status:      models.JobStatusInProgress,
		CurrentStep: string(models.StepValidation),
		CreatedAt:   time.Now(),
		Steps:       []models.PipelineStep{},
		Config: models.ProjectConfig{
			Services: models.ServiceConfig{
				Validation: models.ValidationConfig{
					URL:                   validationURL,
					MaxConcurrentRequests: 2,
					BundleChunkSizeMB:     10,
					FailOnError:           BoolPtr(false),
				},
			},
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{models.StepLocalImport, models.StepValidation},
			},
			Retry: models.RetryConfig{
				MaxAttempts:      1,
				InitialBackoffMs: 100,
				MaxBackoffMs:     1000,
			},
		},
	}
}

func WriteValidationNDJSON(t *testing.T, filename string, data []map[string]any) {
	t.Helper()
	f, err := os.Create(filename)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()

	for _, item := range data {
		bytes, err := json.Marshal(item)
		require.NoError(t, err)
		_, err = f.Write(bytes)
		require.NoError(t, err)
		_, err = f.WriteString("\n")
		require.NoError(t, err)
	}
}
