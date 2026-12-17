package services

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func newDownloadTestClient(timeout, stall time.Duration) *HTTPClient {
	client := NewHTTPClient(timeout, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))
	client.downloadStall = stall
	return client
}

func slowBodyServer(chunks int, pause time.Duration) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range chunks {
			_, _ = w.Write([]byte("x\n"))
			w.(http.Flusher).Flush()
			time.Sleep(pause)
		}
	}))
}

func TestDownloadIgnoresClientTimeoutWhileDataArrives(t *testing.T) {
	server := slowBodyServer(8, 50*time.Millisecond)
	defer server.Close()
	client := newDownloadTestClient(100*time.Millisecond, time.Second)

	var out bytes.Buffer
	n, err := client.Download(server.URL, &out)

	require.NoError(t, err)
	assert.Equal(t, int64(16), n)
}

func TestDownloadWithProgressIgnoresClientTimeoutWhileDataArrives(t *testing.T) {
	server := slowBodyServer(8, 50*time.Millisecond)
	defer server.Close()
	client := newDownloadTestClient(100*time.Millisecond, time.Second)

	var out bytes.Buffer
	n, err := client.DownloadWithProgress(server.URL, &out, func(int64) {})

	require.NoError(t, err)
	assert.Equal(t, int64(16), n)
}

func TestDownloadStopsWhenNoDataArrives(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("x\n"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	defer close(release)
	client := newDownloadTestClient(time.Minute, 200*time.Millisecond)

	var out bytes.Buffer
	start := time.Now()
	_, err := client.Download(server.URL, &out)

	require.Error(t, err)
	assert.ErrorIs(t, err, errDownloadStalled)
	assert.Less(t, time.Since(start), 3*time.Second)
}
