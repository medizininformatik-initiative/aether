package services

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

type serviceCheck struct {
	name  string
	run   func(url string, auth models.AuthConfig) error
	path  string
	verb  string
	label string
}

func newCheckHTTPClient() *HTTPClient {
	return NewHTTPClient(0, models.RetryConfig{MaxAttempts: 3}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))
}

func serviceChecks() []serviceCheck {
	logger := lib.NewLogger(lib.LogLevelError)
	return []serviceCheck{
		{
			name: "DIMP", label: "DIMP", verb: http.MethodGet, path: "/fhir/metadata",
			run: func(url string, auth models.AuthConfig) error {
				return NewDIMPClient(models.DIMPConfig{URL: url, Auth: auth}, nil, newCheckHTTPClient(), logger).Check()
			},
		},
		{
			name: "validator", label: "validation service", verb: http.MethodPost, path: "/validateResource",
			run: func(url string, _ models.AuthConfig) error {
				return NewValidationClient(url, newCheckHTTPClient(), logger).Check()
			},
		},
		{
			name: "send target", label: "FHIR send target", verb: http.MethodGet, path: "/fhir/metadata",
			run: func(url string, auth models.AuthConfig) error {
				return NewFHIRClient(models.SendConfig{URL: url + "/", Auth: auth}, newCheckHTTPClient(), logger).Check()
			},
		},
	}
}

func TestServiceCheck_SendsOneRequestThatChangesNothing(t *testing.T) {
	for _, tc := range serviceChecks() {
		t.Run(tc.name, func(t *testing.T) {
			var method, path, user string
			var body []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, path = r.Method, r.URL.Path
				user, _, _ = r.BasicAuth()
				body, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			err := tc.run(server.URL, models.AuthConfig{Username: "u", Password: "p"})

			require.NoError(t, err)
			assert.Equal(t, tc.verb, method)
			assert.Equal(t, tc.path, path)
			if tc.name != "validator" {
				assert.Equal(t, "u", user)
			}
			if tc.verb == http.MethodPost {
				assert.JSONEq(t, `{"resourceType":"Patient"}`, string(body))
			}
		})
	}
}

func TestServiceCheck_FailsOnWrongPathAndWrongCredentials(t *testing.T) {
	cases := map[string]struct {
		status int
		want   string
	}{
		"not found":    {http.StatusNotFound, "HTTP 404"},
		"unauthorized": {http.StatusUnauthorized, "authentication failed"},
		"forbidden":    {http.StatusForbidden, "authentication failed"},
		"server error": {http.StatusInternalServerError, "HTTP 500"},
	}
	for _, tc := range serviceChecks() {
		for name, c := range cases {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				var calls int
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls++
					w.WriteHeader(c.status)
				}))
				defer server.Close()

				err := tc.run(server.URL, models.AuthConfig{})

				require.Error(t, err)
				assert.Contains(t, err.Error(), c.want)
				assert.Contains(t, err.Error(), tc.label)
				assert.Equal(t, 1, calls, "the check must not retry")
			})
		}
	}
}

func TestServiceCheck_FailsWhenServiceIsUnreachable(t *testing.T) {
	for _, tc := range serviceChecks() {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.NotFoundHandler())
			url := server.URL
			server.Close()

			err := tc.run(url, models.AuthConfig{})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "unreachable")
		})
	}
}

func TestAWSS3Uploader_Check(t *testing.T) {
	cases := map[string]struct {
		status  int
		wantErr bool
	}{
		"bucket exists":    {http.StatusOK, false},
		"bucket not found": {http.StatusNotFound, true},
		"wrong keys":       {http.StatusForbidden, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AWS_CA_BUNDLE", "")
			var method, path string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, path = r.Method, r.URL.Path
				w.WriteHeader(c.status)
			}))
			defer server.Close()
			uploader, err := NewAWSS3Uploader(models.S3Config{
				Endpoint: server.URL, Bucket: "data", Region: "us-east-1",
				AccessKeyID: "key", SecretAccessKey: "secret", UsePathStyle: true,
			}, models.AuthConfig{}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))
			require.NoError(t, err)

			err = uploader.Check(context.Background())

			assert.Equal(t, http.MethodHead, method)
			assert.Equal(t, "/data", path)
			if c.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "bucket data")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
