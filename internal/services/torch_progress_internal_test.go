package services

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func newProgressClient(baseURL string, auth models.AuthConfig) *TORCHClient {
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := NewHTTPClient(2*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)
	return NewTORCHClient(models.TORCHConfig{BaseURL: baseURL, Auth: auth}, httpClient, logger)
}

func TestFetchJobProgressChecked_Support(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		supported bool
	}{
		{"not found", http.StatusNotFound, `{"resourceType":"OperationOutcome"}`, false},
		{"method not allowed", http.StatusMethodNotAllowed, ``, false},
		{"not implemented", http.StatusNotImplemented, ``, false},
		{"body is not a Task", http.StatusOK, `{"resourceType":"OperationOutcome"}`, false},
		{"service unavailable", http.StatusServiceUnavailable, ``, true},
		{"bad gateway", http.StatusBadGateway, ``, true},
		{"internal server error", http.StatusInternalServerError, ``, true},
		{"too many requests", http.StatusTooManyRequests, ``, true},
		{"unauthorized", http.StatusUnauthorized, ``, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			progress, supported := newProgressClient(server.URL, models.AuthConfig{}).fetchJobProgressChecked("abc")

			assert.Nil(t, progress)
			assert.Equal(t, tc.supported, supported)
		})
	}
}

func TestFetchJobProgressChecked_TokenRequestFailureKeepsProgress(t *testing.T) {
	auth := models.AuthConfig{
		OAuthIssuerURI:    "http://127.0.0.1:1",
		OAuthClientID:     "aether",
		OAuthClientSecret: "secret",
	}

	progress, supported := newProgressClient("http://127.0.0.1:1", auth).fetchJobProgressChecked("abc")

	assert.Nil(t, progress)
	assert.True(t, supported)
}

func TestFetchJobProgressChecked_UnusableURLDisablesProgress(t *testing.T) {
	progress, supported := newProgressClient("http://torch\x7f.example", models.AuthConfig{}).fetchJobProgressChecked("abc")

	assert.Nil(t, progress)
	assert.False(t, supported)
}
