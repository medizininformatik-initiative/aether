package integration

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestHTTPClient_Do_RetriesOnTimeout(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer server.Close()

	httpClient := services.NewHTTPClient(50*time.Millisecond, models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 1, MaxBackoffMs: 1}, models.TLSConfig{}, lib.DefaultLogger)

	_, err := httpClient.Get(server.URL)
	require.Error(t, err)
	assert.Equal(t, int32(3), attempts.Load())
}

// TestHTTPClient_Put_Success tests the Put method with a successful response
func TestHTTPClient_Put_Success(t *testing.T) {
	var receivedMethod string
	var receivedContentType string
	var receivedBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedContentType = r.Header.Get("Content-Type")
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	body := []byte(`{"resourceType":"Binary","id":"123"}`)
	resp, err := httpClient.Put(server.URL, "application/fhir+json", body)

	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, "PUT", receivedMethod)
	assert.Equal(t, "application/fhir+json", receivedContentType)
	assert.Equal(t, body, receivedBody)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestHTTPClient_Put_ClientError tests the Put method with a 4xx client error (non-retryable)
func TestHTTPClient_Put_ClientError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad request"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	body := []byte(`{"data":"test"}`)
	resp, err := httpClient.Put(server.URL, "application/json", body)

	// 4xx client errors are non-retryable, response is returned for caller to handle
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

// TestHTTPClient_Put_InvalidURL tests the Put method with an invalid URL
func TestHTTPClient_Put_InvalidURL(t *testing.T) {
	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	body := []byte(`{"data":"test"}`)
	// Use an invalid URL scheme to trigger NewRequest error
	resp, err := httpClient.Put("://invalid-url", "application/json", body)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "failed to create request")
}

// TestHTTPClient_Put_EmptyBody tests the Put method with an empty body
func TestHTTPClient_Put_EmptyBody(t *testing.T) {
	var receivedBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	resp, err := httpClient.Put(server.URL, "application/json", []byte{})

	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, receivedBody)
}

// TestHTTPClient_Put_LargeBody tests the Put method with a large body
func TestHTTPClient_Put_LargeBody(t *testing.T) {
	var receivedBodyLen int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		receivedBodyLen = len(body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	// Create a large body (1MB)
	largeBody := make([]byte, 1024*1024)
	for i := range largeBody {
		largeBody[i] = byte('A' + (i % 26))
	}

	resp, err := httpClient.Put(server.URL, "application/octet-stream", largeBody)

	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusCreated, resp.StatusCode)
	assert.Equal(t, len(largeBody), receivedBodyLen)
}

// TestHTTPClient_Put_CustomContentType tests the Put method with various content types
func TestHTTPClient_Put_CustomContentType(t *testing.T) {
	contentTypes := []string{
		"application/fhir+json",
		"text/plain",
		"application/xml",
		"multipart/form-data",
	}

	for _, expectedCT := range contentTypes {
		t.Run(expectedCT, func(t *testing.T) {
			var receivedContentType string

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedContentType = r.Header.Get("Content-Type")
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			logger := lib.NewLogger(lib.LogLevelDebug)
			httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

			resp, err := httpClient.Put(server.URL, expectedCT, []byte("test"))

			require.NoError(t, err)
			require.NotNil(t, resp)
			_ = resp.Body.Close()

			assert.Equal(t, expectedCT, receivedContentType)
		})
	}
}

// TestHTTPClient_ZeroMaxAttempts verifies that a retry config with zero max
// attempts is treated as a single attempt rather than failing with an error
// that wraps a nil cause.
func TestHTTPClient_ZeroMaxAttempts(t *testing.T) {
	var callCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 0, InitialBackoffMs: 100, MaxBackoffMs: 1000}, models.TLSConfig{}, logger)

	resp, err := httpClient.Get(server.URL)

	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, 1, callCount, "zero max attempts should run exactly one attempt")
}

// TestHTTPClient_BodyReplayedOnRetry verifies that after a retryable 5xx on the
// first attempt, the second attempt receives the identical request body.
func TestHTTPClient_BodyReplayedOnRetry(t *testing.T) {
	body := []byte(`{"resourceType":"Bundle","entry":[{"resource":{"resourceType":"Patient","id":"p1"}}]}`)

	var attemptBodies [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ := io.ReadAll(r.Body)
		attemptBodies = append(attemptBodies, received)
		if len(attemptBodies) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 1, MaxBackoffMs: 5}, models.TLSConfig{}, logger)

	resp, err := httpClient.Post(server.URL, "application/fhir+json", body)

	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()

	require.Len(t, attemptBodies, 2, "expected one retry after the 5xx")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, body, attemptBodies[0], "first attempt should receive the full body")
	assert.Equal(t, body, attemptBodies[1], "second attempt should receive the identical body")
}

// TestHTTPClient_WithInsecureSkipVerify verifies the TLS transport branch
// where BuildTLSTransport returns a non-nil transport
func TestHTTPClient_WithInsecureSkipVerify(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	tlsConfig := models.TLSConfig{InsecureSkipVerify: true}
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, tlsConfig, logger)

	resp, err := httpClient.Put(server.URL, "application/json", []byte(`{"test":true}`))
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestHTTPClient_WithInvalidCACertPath verifies the TLS error branch
// where BuildTLSTransport returns an error and the client falls back to defaults
func TestHTTPClient_WithInvalidCACertPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelDebug)
	tlsConfig := models.TLSConfig{CACertPath: "/nonexistent/ca.pem"}
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 100, MaxBackoffMs: 1000}, tlsConfig, logger)

	// Should still work — falls back to default transport on TLS error
	resp, err := httpClient.Put(server.URL, "application/json", []byte(`{"test":true}`))
	require.NoError(t, err)
	require.NotNil(t, resp)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestDefaultHTTPClient_TimeoutIsThirtySeconds(t *testing.T) {
	assert.Equal(t, 30*time.Second, services.DefaultHTTPClient().Timeout())
}

// TestHTTPClient_Do_ReplaysNonRewindableBodyOnRetry uses a body without
// GetBody, so the transport cannot replay it and Do must replay it.
func TestHTTPClient_Do_ReplaysNonRewindableBodyOnRetry(t *testing.T) {
	const body = `{"resourceType":"Bundle"}`

	var attemptBodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ := io.ReadAll(r.Body)
		attemptBodies = append(attemptBodies, string(received))
		if len(attemptBodies) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	httpClient := testhelpers.FastHTTPClient(lib.NewLogger(lib.LogLevelError))

	req, err := http.NewRequest(http.MethodPost, server.URL, io.MultiReader(strings.NewReader(body)))
	require.NoError(t, err)
	require.Nil(t, req.GetBody, "the transport must not be able to rewind the body")

	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []string{body, body}, attemptBodies)
}

func TestHTTPClient_Do_NoBackoffAfterLastNetworkErrorAttempt(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	const backoff = 2 * time.Second
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: backoff.Milliseconds(), MaxBackoffMs: backoff.Milliseconds()}, models.TLSConfig{}, logger)

	start := time.Now()
	_, err := httpClient.Get(url)
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
	assert.Less(t, elapsed, backoff/2, "no attempt follows, so the client must not wait")
}

func TestProgressReader_SkipsCallbackForEmptyRead(t *testing.T) {
	var reported []int64
	reader := &services.ProgressReader{
		Reader:   strings.NewReader("abc"),
		Callback: func(total int64) { reported = append(reported, total) },
	}

	data, err := io.ReadAll(reader)

	require.NoError(t, err)
	assert.Equal(t, "abc", string(data))
	assert.Equal(t, []int64{3}, reported, "the read at EOF returns no bytes and must not report progress")
}

func TestHTTPClient_Download_TruncatedBodyIsNetworkError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\npartial")
		_ = buf.Flush()
	}))
	defer server.Close()

	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.DefaultLogger)

	var sink strings.Builder
	_, err := httpClient.Download(server.URL, &sink)

	require.Error(t, err)
	assert.True(t, lib.IsNetworkError(err), "a truncated HTTP body is transient: %v", err)
	assert.Equal(t, "partial", sink.String())
}

func TestHTTPClient_DoFHIRJSON_StatusErrorBodyIsCapped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(strings.Repeat("x", 1<<20)))
	}))
	defer server.Close()

	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.DefaultLogger)

	err := httpClient.DoFHIRJSON(services.FHIRRequest{Method: http.MethodPost, URL: server.URL, Service: "DIMP"}, nil)

	var svcErr *services.ServiceError
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, strings.Repeat("x", 64<<10)+"\n[truncated after 65536 bytes]", svcErr.Body)
}

func TestHTTPClient_DoFHIRJSON_ConnectionClosedInBodyIsNetworkError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/fhir+json\r\nConnection: close\r\n\r\n{\"resourceType\":\"Pat")
		_ = buf.Flush()
	}))
	defer server.Close()

	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.DefaultLogger)

	var out map[string]any
	err := httpClient.DoFHIRJSON(services.FHIRRequest{Method: http.MethodPost, URL: server.URL, Service: "DIMP"}, &out)

	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.True(t, lib.IsNetworkError(err))
}

func TestHTTPClient_Download_StatusErrorKeepsNoBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>not here</html>"))
	}))
	defer server.Close()

	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.DefaultLogger)

	_, err := httpClient.Download(server.URL, io.Discard)

	var svcErr *services.ServiceError
	require.ErrorAs(t, err, &svcErr)
	assert.Empty(t, svcErr.Body)
	assert.NotContains(t, err.Error(), "not here")
}

func TestHTTPClient_Download_StatusErrorIsClassified(t *testing.T) {
	tests := []struct {
		status    int
		retryable bool
	}{
		{http.StatusServiceUnavailable, true},
		{http.StatusTooManyRequests, true},
		{http.StatusRequestTimeout, true},
		{http.StatusNotFound, false},
		{http.StatusForbidden, false},
	}

	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.DefaultLogger)

			for name, download := range map[string]func(io.Writer) (int64, error){
				"Download": func(w io.Writer) (int64, error) { return httpClient.Download(server.URL, w) },
				"DownloadWithProgress": func(w io.Writer) (int64, error) {
					return httpClient.DownloadWithProgress(server.URL, w, nil)
				},
			} {
				t.Run(name, func(t *testing.T) {
					_, err := download(io.Discard)

					var svcErr *services.ServiceError
					require.ErrorAs(t, err, &svcErr)
					assert.Equal(t, tt.status, svcErr.StatusCode)
					assert.Equal(t, tt.retryable, svcErr.IsRetryable())
					assert.Contains(t, err.Error(), strconv.Itoa(tt.status))
				})
			}
		})
	}
}
