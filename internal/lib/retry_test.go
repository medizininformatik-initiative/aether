package lib_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestCalculateBackoff(t *testing.T) {
	const (
		initialMs = int64(100)
		maxMs     = int64(30000)
	)

	tests := []struct {
		name     string
		attempt  int
		initial  int64
		max      int64
		expected time.Duration
	}{
		{
			name:     "negative attempt clamps to zero base delay",
			attempt:  -5,
			initial:  initialMs,
			max:      maxMs,
			expected: 100 * time.Millisecond,
		},
		{
			name:     "attempt zero yields base delay",
			attempt:  0,
			initial:  initialMs,
			max:      maxMs,
			expected: 100 * time.Millisecond,
		},
		{
			name:     "exponential growth",
			attempt:  3,
			initial:  initialMs,
			max:      maxMs,
			expected: 800 * time.Millisecond,
		},
		{
			name:     "capped at max backoff",
			attempt:  10,
			initial:  initialMs,
			max:      maxMs,
			expected: 30000 * time.Millisecond,
		},
		{
			name:     "very large attempt does not overflow and is capped",
			attempt:  1024,
			initial:  initialMs,
			max:      maxMs,
			expected: 30000 * time.Millisecond,
		},
		{
			name:     "initial larger than max is capped to max",
			attempt:  0,
			initial:  50000,
			max:      maxMs,
			expected: 30000 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lib.CalculateBackoff(tt.attempt, tt.initial, tt.max)
			assert.Equal(t, tt.expected, got)

			// Result must always stay within [0, maxBackoff].
			assert.GreaterOrEqual(t, got, time.Duration(0))
			assert.LessOrEqual(t, got, time.Duration(tt.max)*time.Millisecond)
		})
	}
}

func TestIsNetworkError_IgnoresErrorText(t *testing.T) {
	_, pathErr := os.Open(filepath.Join(t.TempDir(), "timeout.ndjson"))
	require.Error(t, pathErr)

	tests := []struct {
		name string
		err  error
	}{
		{name: "file name contains timeout", err: pathErr},
		{name: "wrapped file name contains timeout", err: fmt.Errorf("import failed: %w", pathErr)},
		{name: "text names eof and connection reset", err: errors.New("read eof: connection reset by peer")},
		{name: "dial with a permanent cause", err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no usable address")}},
		{name: "TLS alert from the server", err: &url.Error{Op: "Get", URL: "https://timeout.example", Err: &net.OpError{Op: "remote error", Net: "tcp", Err: errors.New("tls: bad certificate")}}},
		{name: "nil error", err: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, lib.IsNetworkError(tt.err))
		})
	}
}

func TestIsNetworkError_InvalidPortIsNotNetworkError(t *testing.T) {
	resp, err := http.Get("http://127.0.0.1:99999/")
	if err == nil {
		_ = resp.Body.Close()
	}

	var addrErr *net.AddrError
	require.ErrorAs(t, err, &addrErr)
	assert.False(t, lib.IsNetworkError(err))
}

func TestIsNetworkError_RealTransportFailures(t *testing.T) {
	tests := []struct {
		name string
		err  func(t *testing.T) error
	}{
		{name: "connection refused", err: refusedConnectionError},
		{name: "connection reset", err: resetConnectionError},
		{name: "client timeout", err: clientTimeoutError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.err(t)
			require.Error(t, err)
			assert.True(t, lib.IsNetworkError(err))
			assert.True(t, lib.IsNetworkError(fmt.Errorf("fetch failed: %w", err)))
		})
	}
}

func TestIsNetworkError_TypedErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "context deadline exceeded", err: context.DeadlineExceeded},
		{name: "wrapped context deadline exceeded", err: fmt.Errorf("x: %w", context.DeadlineExceeded)},
		{name: "socket read failure", err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("use of closed network connection")}},
		{name: "socket write failure", err: &net.OpError{Op: "write", Net: "tcp", Err: errors.New("use of closed network connection")}},
		{name: "dial refused", err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}},
		{name: "DNS not found", err: &net.DNSError{Err: "no such host", Name: "example.invalid", IsNotFound: true}},
		{name: "wrapped ECONNRESET", err: fmt.Errorf("x: %w", syscall.ECONNRESET)},
		{name: "ECONNREFUSED", err: syscall.ECONNREFUSED},
		{name: "ECONNABORTED", err: syscall.ECONNABORTED},
		{name: "EPIPE", err: syscall.EPIPE},
		{name: "ENETUNREACH", err: syscall.ENETUNREACH},
		{name: "EHOSTUNREACH", err: syscall.EHOSTUNREACH},
		{name: "ETIMEDOUT", err: syscall.ETIMEDOUT},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.True(t, lib.IsNetworkError(tt.err))
		})
	}
}

func refusedConnectionError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())

	resp, err := http.Get("http://" + addr)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

func resetConnectionError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		// A zero linger time makes Close send a RST instead of a FIN.
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}()

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + l.Addr().String())
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

func clientTimeoutError(t *testing.T) error {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	client := &http.Client{Timeout: 50 * time.Millisecond}
	resp, err := client.Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

func TestIsNetworkError_EndOfStream(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "server closes before response", err: closedBeforeResponseError(t), expected: true},
		{name: "unexpected EOF inside url error", err: &url.Error{Op: "Get", URL: "http://x", Err: io.ErrUnexpectedEOF}, expected: true},
		{name: "unexpected EOF inside body read error", err: &lib.BodyReadError{Err: io.ErrUnexpectedEOF}, expected: true},
		{name: "EOF inside wrapped body read error", err: fmt.Errorf("failed to download: %w", &lib.BodyReadError{Err: io.ErrUnexpectedEOF}), expected: true},
		{name: "wrapped unexpected EOF", err: fmt.Errorf("x: %w", io.ErrUnexpectedEOF), expected: false},
		{name: "bare EOF", err: io.EOF, expected: false},
		{name: "wrapped EOF", err: fmt.Errorf("read body: %w", io.EOF), expected: false},
		{name: "body read error with other cause", err: &lib.BodyReadError{Err: errors.New("bad gzip header")}, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, lib.IsNetworkError(tt.err))
		})
	}
}

func TestBodyReadError_KeepsMessageAndCause(t *testing.T) {
	err := &lib.BodyReadError{Err: io.ErrUnexpectedEOF}

	assert.Equal(t, io.ErrUnexpectedEOF.Error(), err.Error())
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func closedBeforeResponseError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		// Read the request first: a close with unread data sends a RST, not a FIN.
		_, _ = http.ReadRequest(bufio.NewReader(conn))
		_ = conn.Close()
	}()

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + l.Addr().String())
	if err == nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, io.EOF)
	return err
}

func TestShouldRetry(t *testing.T) {
	tests := []struct {
		name           string
		errorType      models.ErrorType
		currentRetries int
		maxRetries     int
		expected       bool
	}{
		{
			name:           "transient below max retries",
			errorType:      models.ErrorTypeTransient,
			currentRetries: 1,
			maxRetries:     3,
			expected:       true,
		},
		{
			name:           "transient at max retries boundary",
			errorType:      models.ErrorTypeTransient,
			currentRetries: 3,
			maxRetries:     3,
			expected:       false,
		},
		{
			name:           "transient one below max retries boundary",
			errorType:      models.ErrorTypeTransient,
			currentRetries: 2,
			maxRetries:     3,
			expected:       true,
		},
		{
			name:           "non-transient never retries",
			errorType:      models.ErrorTypeNonTransient,
			currentRetries: 0,
			maxRetries:     3,
			expected:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, lib.ShouldRetry(tt.errorType, tt.currentRetries, tt.maxRetries))
		})
	}
}

func TestIsPermanentConnectError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "unknown certificate authority", err: &url.Error{Op: "Get", URL: "https://torch.example", Err: x509.UnknownAuthorityError{}}, want: true},
		{name: "certificate for another host", err: &url.Error{Op: "Get", URL: "https://torch.example", Err: x509.HostnameError{Host: "torch.example"}}, want: true},
		{name: "expired certificate", err: fmt.Errorf("poll: %w", x509.CertificateInvalidError{Reason: x509.Expired}), want: true},
		{name: "certificate verification in a TLS handshake", err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, want: true},
		{name: "unknown host", err: &net.DNSError{Err: "no such host", Name: "torch.example", IsNotFound: true}, want: true},
		{name: "DNS server that does not answer", err: &net.DNSError{Err: "server misbehaving", Name: "torch.example", IsTemporary: true}, want: false},
		{name: "connection reset", err: &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, want: false},
		{name: "timeout", err: &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, want: false},
		{name: "error text names a certificate", err: errors.New("x509: certificate signed by unknown authority"), want: false},
		{name: "nil error", err: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, lib.IsPermanentConnectError(tt.err))
		})
	}
}
