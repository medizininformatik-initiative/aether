package integration

import (
	"bytes"
	"context"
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
	"github.com/medizininformatik-initiative/aether/internal/send"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestExecuteSendStep_TransferPrintsOneBasedBinaryProgress(t *testing.T) {
	server := newSendOKServer(t)

	tmpDir := t.TempDir()
	jobID := "test-send-progress"
	jobDir := testhelpers.StageTransferSendInput(t, tmpDir, jobID)
	require.NoError(t, os.WriteFile(filepath.Join(jobDir, "csv", "second.csv"), []byte("id\n2\n"), 0o600))

	job := testhelpers.CreateSendTestJob(server.URL, jobID, tmpDir)

	stop := testhelpers.CaptureStdoutForTest(t)
	err := testhelpers.RunPipelineStep(models.StepSend, job, jobDir, lib.NewLogger(lib.LogLevelError))
	out := stop()
	require.NoError(t, err)

	assert.Contains(t, out, "Uploading Binary 1/2...")
	assert.Contains(t, out, "Uploading Binary 2/2...")
	assert.Contains(t, out, "Transfer complete (2 files sent)\n")
}

func TestSend_S3Upload_SummaryReportsUploadedAndSkippedFilesSeparately(t *testing.T) {
	tests := []struct {
		name      string
		recorded  int
		wantParts []string
	}{
		{
			name:      "nothing skipped",
			wantParts: []string{"✓ Uploaded 2 files (12 B) to s3://test-bucket in ", "s\n"},
		},
		{
			name:      "one skipped",
			recorded:  1,
			wantParts: []string{"✓ Uploaded 1 file (6 B) to s3://test-bucket in ", "s, 1 unchanged file skipped\n"},
		},
		{
			name:      "all skipped",
			recorded:  2,
			wantParts: []string{"✓ Uploaded 0 files (0 B) to s3://test-bucket in ", "s, 2 unchanged files skipped\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testhelpers.InstallMockS3(t)
			req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
			seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files[:tt.recorded]...)

			stop := testhelpers.CaptureStdoutForTest(t)
			_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))
			out := stop()

			require.NoError(t, err)
			for _, part := range tt.wantParts {
				assert.Contains(t, out, part)
			}
		})
	}
}

func TestSend_S3Upload_DebugLogCountsUploadedAndSkippedFiles(t *testing.T) {
	testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv", "c.csv")
	seedS3Manifest(t, req, testBucketTarget, testhelpers.S3ResumeJob, req.Files[0])
	var logs bytes.Buffer

	stop := testhelpers.CaptureStdoutForTest(t)
	_, err := send.Send(context.Background(), req, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs))
	stop()

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "files_uploaded 2")
	assert.Contains(t, logs.String(), "files_skipped 1")
}

func newSendOKServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/fhir+json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"resourceType":"Bundle","type":"transaction-response"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// runFHIRSendWithFiles writes one Patient resource to each named file and
// returns the stdout and the log output of the send step.
func runFHIRSendWithFiles(t *testing.T, fileNames ...string) (stdout, logs string) {
	t.Helper()
	server := newSendOKServer(t)

	tmpDir := t.TempDir()
	jobID := "test-fhir-headers"
	jobDir := filepath.Join(tmpDir, jobID)
	inputDir := filepath.Join(jobDir, "dimp")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	for _, name := range fileNames {
		require.NoError(t, os.WriteFile(filepath.Join(inputDir, name), []byte(`{"resourceType":"Patient","id":"p1"}`+"\n"), 0644))
	}

	job := createFHIRSendTestJob(server.URL, jobID, tmpDir)

	var logBuf bytes.Buffer
	stop := testhelpers.CaptureStdoutForTest(t)
	err := testhelpers.RunPipelineStep(models.StepSend, job, jobDir, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logBuf))
	stdout = stop()
	require.NoError(t, err)
	return stdout, logBuf.String()
}

func TestExecuteSendStep_FHIR_PrintsCoreHeaderThenOtherHeaderOnce(t *testing.T) {
	out, _ := runFHIRSendWithFiles(t, "core.ndjson", "Observation.ndjson", "Patient.ndjson")

	coreHeader := "Processing core files first (1 file(s)):"
	otherHeader := "Processing other files (2 file(s)):"
	require.Contains(t, out, coreHeader)
	require.Equal(t, 1, strings.Count(out, otherHeader), out)

	coreAt := strings.Index(out, coreHeader)
	coreFileAt := strings.Index(out, "✓ core.ndjson")
	otherAt := strings.Index(out, otherHeader)
	firstOtherFileAt := strings.Index(out, "✓ Observation.ndjson")
	assert.Less(t, coreAt, coreFileAt)
	assert.Less(t, coreFileAt, otherAt)
	assert.Less(t, otherAt, firstOtherFileAt)
}

func TestExecuteSendStep_FHIR_WithoutCoreFilePrintsNoGroupHeaders(t *testing.T) {
	out, _ := runFHIRSendWithFiles(t, "Observation.ndjson", "Patient.ndjson")

	assert.Contains(t, out, "✓ Observation.ndjson")
	assert.NotContains(t, out, "Processing core files first")
	assert.NotContains(t, out, "Processing other files")
}

func TestExecuteSendStep_FHIR_ClosesInputFilesWithoutWarning(t *testing.T) {
	_, logs := runFHIRSendWithFiles(t, "Patient.ndjson")

	require.Contains(t, logs, "Direct resource load send step completed")
	assert.NotContains(t, logs, "Failed to close file reader")
}

// runS3SendWithJobDirSetup runs the S3 send step with one input file. prepare
// changes the job directory before the step starts. It returns the log output
// and the uploaded S3 keys.
func runS3SendWithJobDirSetup(t *testing.T, prepare func(jobDir string)) (logs string, uploadedKeys []string) {
	t.Helper()
	mock := &services.MockS3Uploader{Bucket: "test-bucket"}
	send.SetS3UploaderFactoryForTesting(func(_ models.S3Config, _ models.AuthConfig, _ models.TLSConfig, _ *lib.Logger) (services.S3Uploader, error) {
		return mock, nil
	})
	defer send.ResetS3UploaderFactory()

	tmpDir := t.TempDir()
	jobID := "test-s3-manifest-log"
	jobDir := filepath.Join(tmpDir, jobID)
	inputDir := filepath.Join(jobDir, "dimp")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "Patient.ndjson"), []byte(`{"resourceType":"Patient","id":"1"}`+"\n"), 0644))
	prepare(jobDir)

	job := createS3SendTestJob(jobID, tmpDir)
	var logBuf bytes.Buffer
	require.NoError(t, testhelpers.RunPipelineStep(models.StepSend, job, jobDir, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logBuf)))
	return logBuf.String(), mock.UploadedKeys
}

func TestExecuteSendStep_S3_CorruptManifestLogsWarningAndStartsFresh(t *testing.T) {
	logs, keys := runS3SendWithJobDirSetup(t, func(jobDir string) {
		require.NoError(t, os.WriteFile(models.GetUploadManifestPath(jobDir), []byte("{not json"), 0644))
	})

	assert.Contains(t, logs, "Failed to load send manifest, starting fresh")
	assert.Len(t, keys, 1)
}

func TestExecuteSendStep_S3_ManifestSaveErrorLogsWarningAndContinues(t *testing.T) {
	logs, keys := runS3SendWithJobDirSetup(t, func(jobDir string) {
		// A directory at the temp path makes the manifest write fail.
		require.NoError(t, os.MkdirAll(models.GetUploadManifestPath(jobDir)+".tmp", 0755))
	})

	assert.Contains(t, logs, "Failed to save send manifest")
	assert.NotContains(t, logs, "Failed to load send manifest")
	assert.Len(t, keys, 1)
}
