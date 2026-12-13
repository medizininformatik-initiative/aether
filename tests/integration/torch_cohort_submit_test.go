package integration

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// newCohortSubmitClient returns a TORCH client for server and the path of a
// CRTDL file.
func newCohortSubmitClient(t *testing.T, server *httptest.Server, logger *lib.Logger) (*services.TORCHClient, string) {
	t.Helper()
	crtdlPath := filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath, []byte(testhelpers.CohortCRTDLContent), 0o600))

	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 10, MaxBackoffMs: 10}, models.TLSConfig{}, logger)
	client := services.NewTORCHClient(models.TORCHConfig{
		BaseURL:            server.URL,
		Auth:               models.AuthConfig{Username: "u", Password: "p"},
		ExtractionTimeout:  time.Minute,
		PollingInterval:    10 * time.Millisecond,
		MaxPollingInterval: 50 * time.Millisecond,
	}, httpClient, logger)
	return client, crtdlPath
}

// acceptingTORCH answers every request with 202 and records the raw bodies.
func acceptingTORCH(t *testing.T, bodies *[][]byte) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		*bodies = append(*bodies, body)
		w.Header().Set("Content-Location", server.URL+"/fhir/__status/job-1")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTORCHClient_SubmitExtraction_SendsPatientParametersAfterCRTDLInOrder(t *testing.T) {
	var bodies [][]byte
	server := acceptingTORCH(t, &bodies)
	client, crtdlPath := newCohortSubmitClient(t, server, lib.NewLogger(lib.LogLevelDebug))

	_, err := client.SubmitExtraction(crtdlPath, []string{"pat-alpha-7f3", "Patient/pat-bravo-9c1", "pat-charlie-2d5"})

	require.NoError(t, err)
	require.Len(t, bodies, 1)
	var got struct {
		ResourceType string `json:"resourceType"`
		Parameter    []struct {
			Name              string `json:"name"`
			ValueBase64Binary string `json:"valueBase64Binary"`
			ValueString       string `json:"valueString"`
		} `json:"parameter"`
	}
	require.NoError(t, json.Unmarshal(bodies[0], &got))
	assert.Equal(t, "Parameters", got.ResourceType)
	require.Len(t, got.Parameter, 4)
	assert.Equal(t, "crtdl", got.Parameter[0].Name)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(testhelpers.CohortCRTDLContent)), got.Parameter[0].ValueBase64Binary)
	for i, id := range []string{"pat-alpha-7f3", "Patient/pat-bravo-9c1", "pat-charlie-2d5"} {
		assert.Equal(t, "patient", got.Parameter[i+1].Name)
		assert.Equal(t, id, got.Parameter[i+1].ValueString)
		assert.Empty(t, got.Parameter[i+1].ValueBase64Binary)
	}
}

func TestTORCHClient_SubmitExtraction_WithoutPatientIDsSendsCRTDLOnly(t *testing.T) {
	for name, ids := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			var bodies [][]byte
			server := acceptingTORCH(t, &bodies)
			client, crtdlPath := newCohortSubmitClient(t, server, lib.NewLogger(lib.LogLevelDebug))

			_, err := client.SubmitExtraction(crtdlPath, ids)

			require.NoError(t, err)
			require.Len(t, bodies, 1)
			want := `{"resourceType":"Parameters","parameter":[{"name":"crtdl","valueBase64Binary":"` +
				base64.StdEncoding.EncodeToString([]byte(testhelpers.CohortCRTDLContent)) + `"}]}`
			assert.Equal(t, want, string(bodies[0]))
		})
	}
}

func TestTORCHClient_SubmitExtraction_RejectionWithCohortHidesResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"issue":[{"diagnostics":"unknown patient pat-alpha-7f3"}]}`))
	}))
	defer server.Close()
	var logs bytes.Buffer
	client, crtdlPath := newCohortSubmitClient(t, server, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs))

	_, err := client.SubmitExtraction(crtdlPath, []string{"pat-alpha-7f3", "pat-bravo-9c1"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "400")
	assert.NotContains(t, err.Error(), "pat-alpha-7f3")
	assert.NotContains(t, err.Error(), "pat-bravo-9c1")
	assert.NotContains(t, logs.String(), "pat-alpha-7f3")
	assert.NotContains(t, logs.String(), "pat-bravo-9c1")
	assert.Contains(t, logs.String(), "400")

	var torchErr *services.TORCHError
	require.ErrorAs(t, err, &torchErr)
	assert.Equal(t, http.StatusBadRequest, torchErr.StatusCode)
	assert.Equal(t, models.ErrorTypeNonTransient, torchErr.ErrorType)
}

func TestTORCHClient_SubmitExtraction_RejectionWithoutCohortReportsResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("crtdl rejected: reason-zz9"))
	}))
	defer server.Close()
	var logs bytes.Buffer
	client, crtdlPath := newCohortSubmitClient(t, server, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs))

	_, err := client.SubmitExtraction(crtdlPath, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason-zz9")
	assert.Contains(t, logs.String(), "reason-zz9")
	assert.NotContains(t, logs.String(), "patient_ids")
}

func TestTORCHClient_SubmitExtraction_LogsOnlyTheCountOfPatientIDs(t *testing.T) {
	var bodies [][]byte
	server := acceptingTORCH(t, &bodies)
	var logs bytes.Buffer
	client, crtdlPath := newCohortSubmitClient(t, server, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs))

	_, err := client.SubmitExtraction(crtdlPath, []string{"pat-alpha-7f3", "pat-bravo-9c1"})

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "patient_ids 2")
	assert.NotContains(t, logs.String(), "pat-alpha-7f3")
	assert.NotContains(t, logs.String(), "pat-bravo-9c1")
}

func TestTORCHClient_SubmitExtraction_InvalidBaseURLFailsBeforeAnyRequest(t *testing.T) {
	logger := lib.NewLogger(lib.LogLevelError)
	crtdlPath := filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath, []byte(testhelpers.CohortCRTDLContent), 0o600))
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 10, MaxBackoffMs: 10}, models.TLSConfig{}, logger)
	client := services.NewTORCHClient(models.TORCHConfig{
		BaseURL: "http://[::1",
		Auth:    models.AuthConfig{Username: "u", Password: "p"},
	}, httpClient, logger)

	_, err := client.SubmitExtraction(crtdlPath, []string{"pat-alpha-7f3"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create request")
	assert.NotContains(t, err.Error(), "pat-alpha-7f3")
}
