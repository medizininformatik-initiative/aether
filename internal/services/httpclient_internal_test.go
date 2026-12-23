package services

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// A real dial timeout needs an address that drops packets, which makes a
// test slow and flaky. These errors have the same shape as the errors that
// http.Client returns.
func TestIsClientTimeout(t *testing.T) {
	tests := map[string]struct {
		err      error
		expected bool
	}{
		"response timeout": {
			&url.Error{Op: "Post", URL: "http://x", Err: timeoutErr{}}, true,
		},
		"dial timeout": {
			&url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}}, false,
		},
		"read timeout after the connection": {
			&url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "read", Net: "tcp", Err: timeoutErr{}}}, true,
		},
		"connection refused": {
			&url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}, false,
		},
		"body read timeout": {
			fmt.Errorf("failed to parse NDJSON: %w", timeoutErr{}), true,
		},
		"error without timeout": {errors.New("unexpected EOF"), false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, isClientTimeout(tc.err))
		})
	}
}

func truncatedBodyServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\npartial")
		_ = buf.Flush()
	}))
	t.Cleanup(server.Close)
	return server
}

func TestHTTPClients_MarkBodyReadErrors(t *testing.T) {
	server := truncatedBodyServer(t)
	logger := lib.NewLogger(lib.LogLevelError)
	shared := NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	clients := map[string]*http.Client{
		"shared client":   shared.client,
		"download client": shared.newDownloadClient(time.Second),
		"flattener client": NewFlattenerClient(
			models.FlatteningConfig{Timeout: 5 * time.Second}, models.RetryConfig{MaxAttempts: 1}, nil, logger,
		).httpClient.client,
	}

	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			resp, err := client.Get(server.URL)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()

			_, err = io.ReadAll(resp.Body)

			var transportErr *lib.BodyReadError
			require.ErrorAs(t, err, &transportErr)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
		})
	}
}

func TestHTTPClients_ReturnEOFUnwrapped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("complete"))
	}))
	t.Cleanup(server.Close)
	shared := NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))

	resp, err := shared.client.Get(server.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	if err == nil {
		_, err = resp.Body.Read(buf[n:])
	}

	assert.Equal(t, io.EOF, err, "readers compare io.EOF by identity")
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body broke") }
func (failingBody) Close() error             { return nil }

func TestHTTPClient_Do_ReturnsBodyReadError(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
	}))
	t.Cleanup(server.Close)
	client := NewHTTPClient(time.Second, models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 1, MaxBackoffMs: 1},
		models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))

	req, err := http.NewRequest(http.MethodPost, server.URL, failingBody{})
	require.NoError(t, err)

	resp, err := client.Do(req)

	if resp != nil {
		_ = resp.Body.Close()
	}
	require.ErrorContains(t, err, "body broke")
	assert.Zero(t, calls)
}

func TestHTTPClient_Do_SendsFullBodyOnEachAttempt(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if len(bodies) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(server.Close)
	client := NewHTTPClient(time.Second, models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 1, MaxBackoffMs: 1},
		models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))

	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("payload"))
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	assert.Equal(t, []string{"payload", "payload", "payload"}, bodies)
}
