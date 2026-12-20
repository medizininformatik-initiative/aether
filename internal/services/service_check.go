package services

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// serviceCheckTimeout is short, because a start check must fail fast.
const serviceCheckTimeout = 5 * time.Second

// checkRequest describes one request of a start check. The request must not
// change anything on the service.
type checkRequest struct {
	// name is the service name in the error text.
	name        string
	method      string
	url         string
	body        []byte
	contentType string
	auth        models.AuthConfig
}

// check sends the request once. It accepts only a 2xx status, so a wrong path
// and wrong credentials fail.
func (c *HTTPClient) check(r checkRequest) error {
	req, err := http.NewRequest(r.method, r.url, bytes.NewReader(r.body))
	if err != nil {
		return fmt.Errorf("failed to create request for %s check: %w", r.name, err)
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	req.Header.Set("Accept", fhirJSONContentType)

	// The OAuth token request uses the retry loop of the client, so one
	// attempt keeps the complete check inside the time limit.
	client := c.withTimeout(serviceCheckTimeout)
	client.retryConfig.MaxAttempts = 1
	if err := client.ApplyAuth(req, r.auth); err != nil {
		return fmt.Errorf("%s authentication failed at %s: failed to add auth header: %w", r.name, r.url, err)
	}

	resp, err := client.DoOnce(req)
	if err != nil {
		return fmt.Errorf("%s unreachable at %s: %w", r.name, r.url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%s authentication failed at %s: HTTP %d", r.name, r.url, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s check failed at %s: HTTP %d", r.name, r.url, resp.StatusCode)
	}
	return nil
}

// Check reads the CapabilityStatement of the DIMP service, so a wrong URL or
// wrong credentials stop the run before a resource is sent.
func (c *DIMPClient) Check() error {
	return c.httpClient.check(checkRequest{
		name:   "DIMP",
		method: http.MethodGet,
		url:    c.baseURL + "/fhir/metadata",
		auth:   c.auth,
	})
}

// Check sends an empty Patient to the validation service. The service
// validates the resource and stores nothing.
func (c *ValidationClient) Check() error {
	return c.httpClient.check(checkRequest{
		name:        "validation service",
		method:      http.MethodPost,
		url:         c.baseURL + "/validateResource",
		body:        []byte(`{"resourceType":"Patient"}`),
		contentType: fhirJSONContentType,
	})
}

// Check reads the CapabilityStatement of the FHIR send target, so a wrong URL
// or wrong credentials stop the run before a resource is sent.
func (c *FHIRClient) Check() error {
	return c.httpClient.check(checkRequest{
		name:   "FHIR send target",
		method: http.MethodGet,
		url:    strings.TrimSuffix(c.url, "/") + "/fhir/metadata",
		auth:   c.auth,
	})
}

// Check asks the object store for the bucket head, so a wrong endpoint, a
// wrong bucket and wrong credentials stop the run before an upload. The
// request changes nothing.
func (u *AWSS3Uploader) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, serviceCheckTimeout)
	defer cancel()
	if _, err := u.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(u.bucket)}); err != nil {
		return fmt.Errorf("S3 check failed for bucket %s: %w", u.bucket, classifyS3Error(err))
	}
	return nil
}
