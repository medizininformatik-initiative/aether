package testhelpers

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
)

// IdleJobWithStatus persists a job in the torch step with the given status and
// a TORCH server that counts the cancel requests.
func IdleJobWithStatus(t *testing.T, status models.JobStatus, cancelStatus int) (*models.PipelineJob, *atomic.Int32) {
	t.Helper()
	cancels := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/fhir/Task/"+CancelTestTORCHJobID+"/$cancel" {
			cancels.Add(1)
		}
		w.WriteHeader(cancelStatus)
	}))
	t.Cleanup(server.Close)
	job := PersistTORCHExtractionJob(t, server.URL)
	job.Status = status
	require.NoError(t, pipeline.UpdateJob(job.Config.JobsDir, job))
	return job, cancels
}
