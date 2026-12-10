package services

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// S3Uploader defines the interface for uploading files to S3.
type S3Uploader interface {
	UploadFile(ctx context.Context, localPath, s3Key string) (UploadResult, error)
	GetBucket() string
	GetEndpoint() string
}

// UploadResult describes the object that an upload wrote.
type UploadResult struct {
	ETag string
	// SHA256 is the hex SHA-256 of the bytes that the bucket accepted.
	SHA256 string
	Size   int64
}

// AWSS3Uploader implements S3Uploader using the AWS SDK v2.
type AWSS3Uploader struct {
	client *s3.Client
	bucket string
	logger *lib.Logger
}

// proxyAuthTransport wraps an http.RoundTripper to inject a Proxy-Authorization
// header on every request. This allows HTTP-level auth (basic/oauth2) for proxied
// S3 endpoints without conflicting with the AWS Authorization header.
type proxyAuthTransport struct {
	base      http.RoundTripper
	authValue string
}

func (t *proxyAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Proxy-Authorization", t.authValue)
	return t.base.RoundTrip(req)
}

// NewAWSS3Uploader creates a new S3 uploader from config.
func NewAWSS3Uploader(s3Config models.S3Config, auth models.AuthConfig, tlsConfig models.TLSConfig, logger *lib.Logger) (*AWSS3Uploader, error) {
	tlsTransport, err := BuildTLSTransport(tlsConfig, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to build TLS transport for S3 client: %w", err)
	}
	base := http.DefaultTransport
	if tlsTransport != nil {
		base = tlsTransport
	}

	httpClient := &http.Client{Transport: base}

	if auth.Username != "" && auth.Password != "" {
		creds := auth.Username + ":" + auth.Password
		encoded := base64.StdEncoding.EncodeToString([]byte(creds))
		httpClient.Transport = &proxyAuthTransport{
			base:      base,
			authValue: "Basic " + encoded,
		}
	}
	// OAuth2 proxy auth would need token refresh; for now basic auth covers the primary use case

	// Build AWS config with static credentials
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion(s3Config.Region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			s3Config.AccessKeyID,
			s3Config.SecretAccessKey,
			"", // session token not used
		)),
		awsconfig.WithHTTPClient(httpClient),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	// Build S3 client options
	s3Opts := func(o *s3.Options) {
		if s3Config.Endpoint != "" {
			o.BaseEndpoint = aws.String(s3Config.Endpoint)
		}
		o.UsePathStyle = s3Config.UsePathStyle
	}

	client := s3.NewFromConfig(cfg, s3Opts)

	return &AWSS3Uploader{
		client: client,
		bucket: s3Config.Bucket,
		logger: logger,
	}, nil
}

// UploadFile uploads a local file to S3. It hashes the bytes while it sends
// them, so the file is not read once more for the hash.
func (u *AWSS3Uploader) UploadFile(ctx context.Context, localPath, s3Key string) (UploadResult, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return UploadResult{}, fmt.Errorf("failed to open file %s: %w", localPath, err)
	}
	defer func() { _ = file.Close() }()
	body := newHashingBody(file)

	u.logger.Debug("Uploading to S3",
		"bucket", u.bucket,
		"key", s3Key,
		"local_path", localPath)

	result, err := u.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(u.bucket),
		Key:    aws.String(s3Key),
		Body:   body,
	})
	if err != nil {
		return UploadResult{}, classifyS3Error(err)
	}

	etag := ""
	if result.ETag != nil {
		etag = *result.ETag
	}

	u.logger.Debug("S3 upload complete",
		"bucket", u.bucket,
		"key", s3Key,
		"etag", etag)

	size, sum, err := body.sum()
	if err != nil {
		return UploadResult{}, fmt.Errorf("failed to hash file %s: %w", localPath, err)
	}
	return UploadResult{ETag: etag, SHA256: sum, Size: size}, nil
}

// GetBucket returns the configured S3 bucket name.
func (u *AWSS3Uploader) GetBucket() string {
	return u.bucket
}

// GetEndpoint returns the base endpoint that the client uses. Without a
// configured endpoint, the SDK takes it from the environment or from the
// shared AWS configuration. An empty result is the AWS endpoint of the region.
func (u *AWSS3Uploader) GetEndpoint() string {
	return aws.ToString(u.client.Options().BaseEndpoint)
}

// S3Error represents a classified S3 operation failure.
type S3Error struct {
	Message   string
	ErrorType models.ErrorType
}

func (e *S3Error) Error() string {
	return fmt.Sprintf("S3 error: %s", e.Message)
}

// IsRetryable returns whether this S3 error should be retried.
func (e *S3Error) IsRetryable() bool {
	return e.ErrorType == models.ErrorTypeTransient
}

var transientS3ErrorCodes = map[string]bool{
	"SlowDown":             true,
	"ServiceUnavailable":   true,
	"InternalError":        true,
	"RequestTimeout":       true,
	"RequestTimeTooSkewed": true,
	"TooManyRequests":      true,
	"Throttling":           true,
	"ThrottlingException":  true,
}

func classifyS3Error(err error) *S3Error {
	errType := models.ErrorTypeNonTransient
	if isTransientS3Error(err) {
		errType = models.ErrorTypeTransient
	}

	return &S3Error{
		Message:   err.Error(),
		ErrorType: errType,
	}
}

func isTransientS3Error(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && transientS3ErrorCodes[apiErr.ErrorCode()] {
		return true
	}

	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) && isTransientS3Status(statusErr.HTTPStatusCode()) {
		return true
	}

	return lib.IsNetworkError(err)
}

// isTransientS3Status excludes 501 and 505: the endpoint does not support the
// request, so a repeat gets the same answer.
func isTransientS3Status(status int) bool {
	return status != http.StatusNotImplemented &&
		status != http.StatusHTTPVersionNotSupported &&
		models.IsTransientHTTPStatus(status)
}

// ClassifyS3ErrorForTesting exposes classifyS3Error for unit tests.
func ClassifyS3ErrorForTesting(err error) *S3Error {
	return classifyS3Error(err)
}

// MockS3Uploader is a test double for S3Uploader.
type MockS3Uploader struct {
	Bucket       string
	Endpoint     string
	UploadedKeys []string
	UploadErr    error
	ETag         string
	// UploadDelay is the time that each upload takes. A cancelled context ends
	// an upload early.
	UploadDelay time.Duration
	// BeforeUpload, when set, runs before the mock reads the file.
	BeforeUpload func(localPath string)
}

// UploadFile records the upload and returns the configured response. It
// reads the file at localPath for the hash, as the real upload does.
func (m *MockS3Uploader) UploadFile(ctx context.Context, localPath string, s3Key string) (UploadResult, error) {
	if err := ctx.Err(); err != nil {
		return UploadResult{}, err
	}
	select {
	case <-time.After(m.UploadDelay):
	case <-ctx.Done():
		return UploadResult{}, ctx.Err()
	}
	if m.UploadErr != nil {
		return UploadResult{}, m.UploadErr
	}
	if m.BeforeUpload != nil {
		m.BeforeUpload(localPath)
	}
	file, err := os.Open(localPath)
	if err != nil {
		return UploadResult{}, fmt.Errorf("failed to open file %s: %w", localPath, err)
	}
	defer func() { _ = file.Close() }()
	size, sum, err := newHashingBody(file).sum()
	if err != nil {
		return UploadResult{}, err
	}
	m.UploadedKeys = append(m.UploadedKeys, s3Key)
	etag := m.ETag
	if etag == "" {
		etag = fmt.Sprintf("\"mock-etag-%d\"", len(m.UploadedKeys))
	}
	return UploadResult{ETag: etag, SHA256: sum, Size: size}, nil
}

// GetBucket returns the mock bucket name.
func (m *MockS3Uploader) GetBucket() string {
	return m.Bucket
}

// GetEndpoint returns the mock endpoint.
func (m *MockS3Uploader) GetEndpoint() string {
	return m.Endpoint
}
