package testhelpers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func CreateDIMPTestLogger() *lib.Logger {
	return lib.NewLogger(lib.LogLevelDebug)
}

func CreateDIMPTestJob(dimpURL string) *models.PipelineJob {
	job := &models.PipelineJob{
		JobID:       "test-dimp-job",
		Status:      models.JobStatusInProgress,
		CurrentStep: string(models.StepDIMP),
		CreatedAt:   time.Now(),
		Steps:       []models.PipelineStep{},
		Config: models.ProjectConfig{
			Services: models.ServiceConfig{
				DIMP: models.DIMPConfig{
					URL:                    dimpURL,
					BundleSplitThresholdMB: 10,
				},
			},
			Retry: FastRetryConfig(),
		},
	}
	// Include import step before DIMP (required for GetStepInputDir to work correctly)
	job.Config.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport, models.StepDIMP}
	return job
}

func CreateMockDIMPServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var resource map[string]any
		_ = json.NewDecoder(r.Body).Decode(&resource)

		// Pseudonymize resource by adding prefix
		if id, ok := resource["id"].(string); ok {
			resource["id"] = "pseudo-" + id
		}

		w.Header().Set("Content-Type", "application/json")
		// Ignore errors in test server - test framework will handle write failures
		_ = json.NewEncoder(w).Encode(resource)
	}))
}

func WriteDIMPNDJSON(t *testing.T, filename string, data []map[string]any) {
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

func ReadDIMPNDJSON(t *testing.T, filename string) []map[string]any {
	bytes, err := os.ReadFile(filename)
	require.NoError(t, err)

	var results []map[string]any
	content := string(bytes)
	for _, line := range strings.Split(content, "\n") {
		if line == "" {
			continue
		}
		var item map[string]any
		err := json.Unmarshal([]byte(line), &item)
		require.NoError(t, err)
		results = append(results, item)
	}

	return results
}
