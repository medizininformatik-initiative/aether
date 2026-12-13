package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func writeS3HashPayload(t *testing.T) (path, sum string) {
	t.Helper()
	content := strings.Repeat("0123456789abcdef", 4096)
	path = filepath.Join(t.TempDir(), "payload.ndjson")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	digest := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(digest[:])
}

func TestAWSS3Uploader_UploadFile_ReturnsSHA256OfFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	uploader, err := services.NewAWSS3Uploader(tlsS3Config(server.URL), models.AuthConfig{}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	path, sum := writeS3HashPayload(t)

	result, err := uploader.UploadFile(context.Background(), path, "job/payload.ndjson")

	require.NoError(t, err)
	assert.Equal(t, sum, result.SHA256)
	assert.Equal(t, int64(65536), result.Size)
}

func TestAWSS3Uploader_UploadFile_HashIsOfLastAttemptWhenFileChangesBetweenAttempts(t *testing.T) {
	path, _ := writeS3HashPayload(t)
	changed := strings.Repeat("fedcba9876543210", 4096)
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.Copy(io.Discard, r.Body)
		if calls == 1 {
			require.NoError(t, os.WriteFile(path, []byte(changed), 0o600))
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	tlsConfig := models.TLSConfig{CACertPath: writeTLSServerCertPEM(t, server)}
	uploader, err := services.NewAWSS3Uploader(tlsS3Config(server.URL), models.AuthConfig{}, tlsConfig, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)

	result, err := uploader.UploadFile(context.Background(), path, "job/payload.ndjson")

	require.NoError(t, err)
	assert.Equal(t, 2, calls)
	digest := sha256.Sum256([]byte(changed))
	assert.Equal(t, hex.EncodeToString(digest[:]), result.SHA256)
}

func TestUploadBody_HashCoversFileThatTheUploadReadOnlyInPart(t *testing.T) {
	path, sum := writeS3HashPayload(t)

	size, got, err := services.HashPartlyReadFileForTesting(path, 1000)

	require.NoError(t, err)
	assert.Equal(t, int64(65536), size)
	assert.Equal(t, sum, got)
}

func TestAWSS3Uploader_UploadFile_HashIsCorrectAfterRetry(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		t.Run(map[bool]string{false: "http", true: "https"}[useTLS], func(t *testing.T) {
			calls := 0
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				_, _ = io.Copy(io.Discard, r.Body)
				if calls == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(http.StatusOK)
			})
			tlsConfig := models.TLSConfig{}
			var server *httptest.Server
			if useTLS {
				server = httptest.NewTLSServer(handler)
				tlsConfig.CACertPath = writeTLSServerCertPEM(t, server)
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()
			uploader, err := services.NewAWSS3Uploader(tlsS3Config(server.URL), models.AuthConfig{}, tlsConfig, lib.NewLogger(lib.LogLevelError))
			require.NoError(t, err)
			path, sum := writeS3HashPayload(t)

			result, err := uploader.UploadFile(context.Background(), path, "job/payload.ndjson")

			require.NoError(t, err)
			assert.Equal(t, 2, calls)
			assert.Equal(t, sum, result.SHA256)
		})
	}
}
