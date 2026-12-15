package lib

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"net"
	"net/url"
	"slices"
	"syscall"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// CalculateBackoff computes exponential backoff duration
// Formula: min(initialBackoff * 2^attempt, maxBackoff)
func CalculateBackoff(attempt int, initialBackoffMs int64, maxBackoffMs int64) time.Duration {
	attempt = max(attempt, 0)
	backoffMs := float64(initialBackoffMs) * math.Pow(2, float64(attempt))
	backoffMs = min(backoffMs, float64(maxBackoffMs))

	return time.Duration(backoffMs) * time.Millisecond
}

// ShouldRetry determines if an operation should be retried based on error type and retry count
func ShouldRetry(errorType models.ErrorType, currentRetries int, maxRetries int) bool {
	// Only retry transient errors
	if errorType != models.ErrorTypeTransient {
		return false
	}

	// Check if we haven't exceeded max retries
	return currentRetries < maxRetries
}

// ClassifyHTTPError determines if an HTTP error is transient or non-transient
func ClassifyHTTPError(statusCode int) models.ErrorType {
	if models.IsTransientHTTPStatus(statusCode) {
		return models.ErrorTypeTransient
	}
	return models.ErrorTypeNonTransient
}

// RetryConfig holds retry strategy parameters
type RetryConfig struct {
	MaxAttempts      int
	InitialBackoffMs int64
	MaxBackoffMs     int64
}

// NewRetryConfigFromModel creates RetryConfig from models.RetryConfig.
// A non-positive MaxAttempts is normalized to a single attempt so the retry
// loop always runs at least once instead of failing with a nil-wrapped error.
func NewRetryConfigFromModel(config models.RetryConfig) RetryConfig {
	return RetryConfig{
		MaxAttempts:      max(config.MaxAttempts, 1),
		InitialBackoffMs: config.InitialBackoffMs,
		MaxBackoffMs:     config.MaxBackoffMs,
	}
}

// IsNetworkError reports whether err is a transient network failure. It
// decides by error type only; the error text is never searched.
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}

	var dnsErr *net.DNSError
	return isTimeout(err) ||
		isSocketFailure(err) ||
		errors.As(err, &dnsErr) ||
		hasTransientErrno(err) ||
		isTruncatedStream(err)
}

// IsPermanentConnectError reports whether a repeat of the request cannot
// succeed: the certificate of the server is not valid, or the host name does
// not exist. It decides by error type only; the error text is never searched.
func IsPermanentConnectError(err error) bool {
	if err == nil {
		return false
	}

	var verifyErr *tls.CertificateVerificationError
	var authorityErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	var dnsErr *net.DNSError
	return errors.As(err, &verifyErr) ||
		errors.As(err, &authorityErr) ||
		errors.As(err, &hostnameErr) ||
		errors.As(err, &invalidErr) ||
		(errors.As(err, &dnsErr) && dnsErr.IsNotFound)
}

// isSocketFailure accepts a failed read or write on an open connection. A
// failed dial counts only through its cause (timeout, DNS error, errno), because
// an invalid address also fails the dial. TLS alerts, which crypto/tls also
// reports as a *net.OpError, are not accepted: a repeat gets the same alert.
func isSocketFailure(err error) bool {
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		return false
	}
	return opErr.Op == "read" || opErr.Op == "write"
}

func isTimeout(err error) bool {
	var timeoutErr interface{ Timeout() bool }
	return errors.As(err, &timeoutErr) && timeoutErr.Timeout()
}

func hasTransientErrno(err error) bool {
	return slices.ContainsFunc(transientErrnos, func(errno syscall.Errno) bool {
		return errors.Is(err, errno)
	})
}

// A bare end of stream is not a network error: a truncated local file
// produces the same error. It counts only when an HTTP client or a
// response body reader reports it.
func isTruncatedStream(err error) bool {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && isEndOfStream(urlErr.Err) {
		return true
	}

	var bodyErr *BodyReadError
	return errors.As(err, &bodyErr) && isEndOfStream(bodyErr.Err)
}

func isEndOfStream(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

var transientErrnos = []syscall.Errno{
	syscall.ECONNREFUSED,
	syscall.ECONNRESET,
	syscall.ECONNABORTED,
	syscall.EPIPE,
	syscall.ENETUNREACH,
	syscall.EHOSTUNREACH,
}
