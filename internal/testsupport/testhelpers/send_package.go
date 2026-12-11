package testhelpers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/send"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func TransferSendConfig(url string) models.SendConfig {
	return models.SendConfig{
		URL:    url,
		SendAs: models.SendModeTransferLoad,
		Transfer: models.TransferConfig{
			ProjectIdentifier:      "TEST-PROJECT",
			OrganizationIdentifier: "test.hospital.de",
		},
	}
}

func WriteSendFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func S3SendConfig() models.SendConfig {
	return models.SendConfig{
		SendAs: models.SendModeS3Upload,
		S3: models.S3Config{
			Region:          "eu-central-1",
			Bucket:          "test-bucket",
			AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
			SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			Timeout:         30 * time.Minute,
		},
	}
}

func InstallMockS3(t *testing.T) *services.MockS3Uploader {
	t.Helper()
	mock := &services.MockS3Uploader{Bucket: "test-bucket"}
	send.SetS3UploaderFactoryForTesting(func(s3Config models.S3Config, _ models.AuthConfig, _ models.TLSConfig, _ *lib.Logger) (services.S3Uploader, error) {
		mock.Bucket = s3Config.Bucket
		mock.Endpoint = s3Config.Endpoint
		return mock, nil
	})
	t.Cleanup(send.ResetS3UploaderFactory)
	return mock
}
