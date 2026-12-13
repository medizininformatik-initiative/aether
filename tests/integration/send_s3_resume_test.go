package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/send"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func sendS3Warnings(t *testing.T, req send.Request) (send.Result, string, error) {
	t.Helper()
	var warnings bytes.Buffer
	result, err := send.Send(context.Background(), req, lib.NewLoggerWithWriter(lib.LogLevelWarn, &warnings))
	return result, warnings.String(), err
}

func TestSend_S3Upload_ManifestRecordsHashOfEachFileAndCompletion(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "sub/b.csv")

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/sub/b.csv"}, mock.UploadedKeys)

	manifest, err := models.LoadSendManifest(req.State.ManifestPath)
	require.NoError(t, err)
	require.NotNil(t, manifest)
	assert.Equal(t, testhelpers.S3ResumeJob, manifest.JobID)
	assert.Equal(t, "test-bucket", manifest.Target.Bucket)
	assert.NotNil(t, manifest.CompletedAt)
	assert.Len(t, manifest.Files, 2)
	for _, file := range req.Files {
		assert.True(t, manifest.HasRecordWithHash(file.Name, testhelpers.RawSHA256(t, file.Path)), file.Name)
	}
}

// seedS3Manifest writes an incomplete manifest for the job and target that has
// a record for each file, with the hash of its current content.
func seedS3Manifest(t *testing.T, req send.Request, target models.SendTarget, jobID string, recorded ...send.File) {
	t.Helper()
	manifest := models.NewSendManifest(jobID, target)
	for _, file := range recorded {
		manifest.Record(file.Name, testhelpers.RawSHA256(t, file.Path))
	}
	require.NoError(t, models.SaveSendManifest(manifest, req.State.ManifestPath))
}

var testBucketTarget = models.SendTarget{Bucket: "test-bucket", Region: "eu-central-1"}

func TestSend_S3Upload_ResumeSkipsFileWithRecordedHash(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files[0])

	result, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/b.csv"}, mock.UploadedKeys)
	assert.Equal(t, 2, result.FilesProcessed)
}

func TestSend_S3Upload_ResumeUploadsFileWhoseContentChanged(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files...)
	testhelpers.WriteSendFile(t, req.Files[0].Path, "changed\n")

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv"}, mock.UploadedKeys)
	manifest, err := models.LoadSendManifest(req.State.ManifestPath)
	require.NoError(t, err)
	assert.True(t, manifest.HasRecordWithHash("a.csv", testhelpers.RawSHA256(t, req.Files[0].Path)))
}

func TestSend_S3Upload_ResumeToAnotherBucketUploadsAllFiles(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files...)
	req.Config.S3.Bucket = "other-bucket"

	_, warnings, err := sendS3Warnings(t, req)

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
	assert.Contains(t, warnings, "Send manifest is for another job or target")
}

func TestSend_S3Upload_ResumeToAnotherEndpointUploadsAllFiles(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	req.Config.S3.Endpoint = "https://s3.one.example"
	seedS3Manifest(t, req, models.SendTarget{URL: "https://s3.one.example", Bucket: "test-bucket", Region: "eu-central-1"}, testhelpers.S3ResumeJob, req.Files...)
	req.Config.S3.Endpoint = "https://s3.two.example"

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
}

// installMockS3ResolvingEndpoint installs a mock uploader that reports the
// endpoint, as an uploader does that takes the endpoint from the environment.
func installMockS3ResolvingEndpoint(t *testing.T, endpoint string) *services.MockS3Uploader {
	t.Helper()
	mock := &services.MockS3Uploader{Bucket: "test-bucket", Endpoint: endpoint}
	send.SetS3UploaderFactoryForTesting(func(models.S3Config, models.AuthConfig, models.TLSConfig, *lib.Logger) (services.S3Uploader, error) {
		return mock, nil
	})
	t.Cleanup(send.ResetS3UploaderFactory)
	return mock
}

func TestSend_S3Upload_ResumeSkipsFilesForEndpointThatTheUploaderResolved(t *testing.T) {
	mock := installMockS3ResolvingEndpoint(t, "https://s3.env.one.example")
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, models.SendTarget{URL: "https://s3.env.one.example", Bucket: "test-bucket", Region: "eu-central-1"}, testhelpers.S3ResumeJob, req.Files...)

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Empty(t, mock.UploadedKeys)
}

func TestSend_S3Upload_ResumeToEndpointFromEnvironmentUploadsAllFiles(t *testing.T) {
	mock := installMockS3ResolvingEndpoint(t, "https://s3.env.two.example")
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	require.Empty(t, req.Config.S3.Endpoint)
	seedS3Manifest(t, req, models.SendTarget{URL: "https://s3.env.one.example", Bucket: "test-bucket", Region: "eu-central-1"}, testhelpers.S3ResumeJob, req.Files...)

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
}

func TestSend_S3Upload_ResumeToAnotherRegionUploadsAllFiles(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, models.SendTarget{Bucket: "test-bucket", Region: "us-east-1"}, testhelpers.S3ResumeJob, req.Files...)

	_, warnings, err := sendS3Warnings(t, req)

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
	assert.Contains(t, warnings, "Send manifest is for another job or target")
}

func TestSend_S3Upload_ResumeOfAnotherJobUploadsAllFiles(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, testBucketTarget, "other-job", req.Files...)

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
}

func TestSend_S3Upload_SendAfterCompleteSendUploadsAllFilesAgain(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	_, err = send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)

	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv", "job-s3/a.csv", "job-s3/b.csv"}, mock.UploadedKeys)
}

func TestSend_S3Upload_ManifestInOldFormatRecordsNothing(t *testing.T) {
	const old = `{"job_id":"%s","bucket":"test-bucket",%s"started_at":"2026-01-01T00:00:00Z","files":%s}`
	record := `[{"local_path":"%s","s3_key":"job-s3/a.csv","etag":"\"e\"","size_bytes":2,"uploaded_at":"2026-01-01T00:00:00Z"}]`
	completed := `"completed_at":"2026-01-02T00:00:00Z",`

	for name, build := range map[string]func(path string) string{
		"with record": func(path string) string {
			return fmt.Sprintf(old, testhelpers.S3ResumeJob, "", fmt.Sprintf(record, path))
		},
		"with record complete": func(path string) string {
			return fmt.Sprintf(old, testhelpers.S3ResumeJob, completed, fmt.Sprintf(record, path))
		},
		"without records": func(string) string { return fmt.Sprintf(old, testhelpers.S3ResumeJob, "", "[]") },
	} {
		t.Run(name, func(t *testing.T) {
			mock := testhelpers.InstallMockS3(t)
			req := testhelpers.S3ResumeRequest(t, "a.csv")
			require.NoError(t, os.WriteFile(req.State.ManifestPath, []byte(build(req.Files[0].Path)), 0o644))

			_, warnings, err := sendS3Warnings(t, req)

			require.NoError(t, err)
			assert.Equal(t, []string{"job-s3/a.csv"}, mock.UploadedKeys)
			assert.Contains(t, warnings, "Send manifest has an old format, uploading all files again")
			assert.NotContains(t, warnings, "Failed to load")
			manifest, err := models.LoadSendManifest(req.State.ManifestPath)
			require.NoError(t, err)
			require.NotNil(t, manifest)
			assert.NotNil(t, manifest.CompletedAt)
			assert.True(t, manifest.HasRecordWithHash("a.csv", testhelpers.RawSHA256(t, req.Files[0].Path)))
		})
	}
}

func TestSend_S3Upload_UnreadableFileStopsSendAndKeepsEarlierRecords(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv", "c.csv")
	require.NoError(t, os.Remove(req.Files[1].Path))

	result, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "b.csv")
	assert.Zero(t, result.FilesProcessed)
	assert.Equal(t, []string{"job-s3/a.csv"}, mock.UploadedKeys)
	manifest, err := models.LoadSendManifest(req.State.ManifestPath)
	require.NoError(t, err)
	require.NotNil(t, manifest)
	assert.Nil(t, manifest.CompletedAt)
	assert.True(t, manifest.HasRecord("a.csv"))
	assert.False(t, manifest.HasRecord("c.csv"))

	testhelpers.WriteSendFile(t, req.Files[1].Path, "b.csv\n")
	_, err = send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/a.csv", "job-s3/b.csv", "job-s3/c.csv"}, mock.UploadedKeys, "the resume skips a.csv")
}

func TestSend_S3Upload_RecordHoldsHashOfUploadedContentWhenFileChangesBeforeUpload(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv")
	mock.BeforeUpload = func(localPath string) { testhelpers.WriteSendFile(t, localPath, "changed\n") }

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	manifest, err := models.LoadSendManifest(req.State.ManifestPath)
	require.NoError(t, err)
	assert.True(t, manifest.HasRecordWithHash("a.csv", testhelpers.RawSHA256(t, req.Files[0].Path)))
}

func TestSend_S3Upload_ResumeUsesGivenHashAndDoesNotReadSkippedFile(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files[0])
	req.Files[0].SHA256 = testhelpers.RawSHA256(t, req.Files[0].Path)
	require.NoError(t, os.Remove(req.Files[0].Path))

	result, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, []string{"job-s3/b.csv"}, mock.UploadedKeys)
	assert.Equal(t, 2, result.FilesProcessed)
}

func TestSend_S3Upload_RecordHoldsHashOfRawBytesOfCompressedFile(t *testing.T) {
	testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t)
	path := filepath.Join(filepath.Dir(req.State.ManifestPath), "a.csv.zst")
	testhelpers.WriteZstdFile(t, path, "id\n1\n")
	req.Files = []send.File{{Path: path, Name: "a.csv.zst"}}

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	manifest, err := models.LoadSendManifest(req.State.ManifestPath)
	require.NoError(t, err)
	assert.True(t, manifest.HasRecordWithHash("a.csv.zst", testhelpers.RawSHA256(t, path)))
}
