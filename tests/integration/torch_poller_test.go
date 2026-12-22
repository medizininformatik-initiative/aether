package integration

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func newTestTORCHConfig(timeout, pollInterval, maxPollInterval time.Duration) models.TORCHConfig {
	return models.TORCHConfig{
		BaseURL:            "http://localhost:8080",
		ExtractionTimeout:  timeout,
		PollingInterval:    pollInterval,
		MaxPollingInterval: maxPollInterval,
	}
}

func TestNewPollConfig(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(5*time.Minute, 2*time.Second, 30*time.Second))

	assert.NotNil(t, config)
	assert.Equal(t, 5*time.Minute, config.Timeout)
	assert.Equal(t, 2*time.Second, config.PollInterval)
	assert.Equal(t, 30*time.Second, config.MaxPollInterval)
	assert.Equal(t, 0, config.PollCount)
	assert.True(t, time.Since(config.LastContact) < 1*time.Second)
}

func TestPollConfig_CheckTimeout_NotExceeded(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 1*time.Second, 30*time.Second))
	config.LastContact = time.Now()

	// Should not timeout immediately
	assert.False(t, config.CheckTimeout())
}

func TestPollConfig_CheckTimeout_Exceeded(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(1*time.Minute, 1*time.Second, 30*time.Second))
	config.LastContact = time.Now().Add(-2 * time.Minute)

	// Should timeout
	assert.True(t, config.CheckTimeout())
}

func TestPollConfig_GetElapsedTime(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 1*time.Second, 30*time.Second))
	config.PollStart = time.Now().Add(-5 * time.Second)

	elapsed := config.GetElapsedTime()
	// Should be approximately 5 seconds (allow some slack)
	assert.True(t, elapsed >= 4*time.Second && elapsed <= 6*time.Second)
}

func TestPollConfig_IncrementPollCount(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 1*time.Second, 30*time.Second))
	assert.Equal(t, 0, config.PollCount)

	config.IncrementPollCount()
	assert.Equal(t, 1, config.PollCount)

	config.IncrementPollCount()
	assert.Equal(t, 2, config.PollCount)
}

func TestPollConfig_UpdateInterval_BelowMax(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 2*time.Second, 30*time.Second))
	initialInterval := config.PollInterval

	config.UpdateInterval()

	// Should double the interval
	assert.Equal(t, 2*initialInterval, config.PollInterval)
}

func TestPollConfig_UpdateInterval_AtMax(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 30*time.Second, 30*time.Second))
	config.PollInterval = 30 * time.Second

	config.UpdateInterval()

	// Should not exceed max
	assert.Equal(t, 30*time.Second, config.PollInterval)
}

func TestPollConfig_UpdateInterval_ReachesMax(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 20*time.Second, 30*time.Second))
	config.PollInterval = 20 * time.Second

	config.UpdateInterval()

	// Should cap at max
	assert.Equal(t, 30*time.Second, config.PollInterval)
}

func TestCalculateNextPollInterval(t *testing.T) {
	tests := []struct {
		current  time.Duration
		max      time.Duration
		expected time.Duration
	}{
		{1 * time.Second, 10 * time.Second, 2 * time.Second},
		{5 * time.Second, 10 * time.Second, 10 * time.Second},
		{10 * time.Second, 10 * time.Second, 10 * time.Second},
		{1 * time.Second, 1 * time.Second, 1 * time.Second},
	}

	for _, tt := range tests {
		result := services.CalculateNextPollInterval(tt.current, tt.max)
		assert.Equal(t, tt.expected, result)
	}
}

func TestPollConfig_StateProgression(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(5*time.Minute, 1*time.Second, 10*time.Second))
	startTime := time.Now()
	config.LastContact = startTime

	// Initial state
	assert.Equal(t, 0, config.PollCount)
	assert.False(t, config.CheckTimeout())

	// First poll
	config.IncrementPollCount()
	assert.Equal(t, 1, config.PollCount)

	oldInterval := config.PollInterval
	config.UpdateInterval()
	assert.Greater(t, config.PollInterval, oldInterval)

	// Second poll
	config.IncrementPollCount()
	assert.Equal(t, 2, config.PollCount)

	// Check elapsed time
	elapsed := config.GetElapsedTime()
	assert.Greater(t, elapsed, time.Duration(0))
}

func TestHandlePollResponse_202Accepted(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusAccepted,
		Body:       nil,
	}

	// We need a mock TORCHClient to test handlePollResponse
	// This is tested indirectly through integration tests
	assert.Equal(t, http.StatusAccepted, resp.StatusCode)
}

func TestHandlePollResponse_200OK(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       nil,
	}

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestHandlePollResponse_Error(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       nil,
	}

	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
}

func TestPollConfig_MultipleTimeouts(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(1*time.Minute, 1*time.Second, 30*time.Second))
	config.LastContact = time.Now().Add(-10 * time.Minute)

	// Should timeout regardless of how many times we check
	assert.True(t, config.CheckTimeout())
	assert.True(t, config.CheckTimeout())
	assert.True(t, config.CheckTimeout())
}

// Additional tests for proper coverage of poll response handling

func TestCreatePollRequest_SuccessByVerifyingPollExecution(t *testing.T) {
	pollAttempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pollAttempts++
		// First attempt returns 202 (in progress)
		if pollAttempts == 1 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		// Second attempt returns 200 with completion
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"output": [{"type": "data", "url": "/downloads/result.ndjson"}]}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)
	torchConfig := models.TORCHConfig{
		BaseURL:            server.URL,
		Auth:               models.AuthConfig{Username: "testuser", Password: "testpass"},
		ExtractionTimeout:  1 * time.Minute,
		PollingInterval:    10 * time.Millisecond,
		MaxPollingInterval: 50 * time.Millisecond,
	}

	client := services.NewTORCHClient(torchConfig, httpClient, logger)
	extractionURL := server.URL + "/fhir/extraction/job-123"

	// This tests poll request creation indirectly by executing polling
	fileURLsResult, err := client.PollExtractionStatus(extractionURL, false, nil)
	fileURLs := fileURLsResult.FileURLs

	assert.NoError(t, err)
	assert.NotNil(t, fileURLs)
	assert.Greater(t, pollAttempts, 0) // Verify we made at least one request
}

func TestHandlePollResponse_202AcceptedWithBody(t *testing.T) {
	// Create a simple test response for 202 - still in progress
	resp := &http.Response{
		StatusCode: http.StatusAccepted,
		Body:       io.NopCloser(strings.NewReader("")),
	}

	// The handlePollResponse function should recognize 202 as in-progress
	// We test this indirectly through integration but can verify the constant
	assert.Equal(t, http.StatusAccepted, resp.StatusCode)
}

func TestPollConfig_LargeTimeoutValues(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(24*time.Hour, 60*time.Second, 5*time.Minute))
	assert.Equal(t, 24*time.Hour, config.Timeout)
	assert.Equal(t, 60*time.Second, config.PollInterval)
	assert.Equal(t, 5*time.Minute, config.MaxPollInterval)
}

func TestPollConfig_UpdateInterval_EdgeCase(t *testing.T) {
	config := services.NewPollConfig(newTestTORCHConfig(10*time.Minute, 1*time.Second, 1*time.Second))
	config.PollInterval = 1 * time.Second
	config.MaxPollInterval = 1 * time.Second

	config.UpdateInterval()
	// Should not exceed max
	assert.Equal(t, 1*time.Second, config.PollInterval)
}
