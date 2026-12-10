package integration

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// TestPipelineImportError_UnreachableURL verifies error handling for unreachable HTTP URLs
func TestPipelineImportError_UnreachableURL(t *testing.T) {
	// Use unreachable URL (connection refused)
	unreachableURL := "http://192.0.2.1:8080/unreachable.ndjson" // 192.0.2.1 is TEST-NET-1, guaranteed non-routable

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 10, // Short backoff for fast test
			MaxBackoffMs:     100,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.NewHTTPClient(2*time.Second, config.Retry, models.TLSConfig{}, logger)

	// Create job with unreachable URL
	job, err := pipeline.CreateJob(models.GenerateJobID(), unreachableURL, "", config, logger)
	require.NoError(t, err, "Job creation should succeed")
	assert.Equal(t, models.InputTypeHTTP, job.InputType, "Input type should be HTTP")

	// Start job
	startedJob := pipeline.StartJob(job)

	// Execute import - should fail
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error
	assert.Error(t, err, "Import should fail for unreachable URL")
	assert.NotNil(t, importedJob, "Job should be returned even on failure")

	// Verify import step failed
	importStep, found := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	require.True(t, found, "Import step should exist")
	assert.Equal(t, models.StepStatusFailed, importStep.Status, "Import step should be failed")
	assert.NotNil(t, importStep.LastError, "Should have error details")

	// Network errors should be classified as transient
	assert.Equal(t, models.ErrorTypeTransient, importStep.LastError.Type,
		"Network errors should be transient")

	// Note: Retries happen at the HTTP client level, not at the pipeline step level
	// The HTTP client will retry internally based on its retry config

	// Verify the error message indicates retries happened
	assert.Contains(t, err.Error(), "failed after", "Error should indicate retry attempts")

	// Verify no partial file was created
	importDir := services.GetJobOutputDir(jobsDir, job.JobID, models.StepName(job.CurrentStep))
	files, _ := filepath.Glob(filepath.Join(importDir, "*.ndjson"))
	assert.Empty(t, files, "No files should be created on failed download")
}

// TestPipelineImportError_HTTP404 verifies error handling for 404 Not Found
func TestPipelineImportError_HTTP404(t *testing.T) {
	// Create server that returns 404
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("Not Found"))
	}))
	defer server.Close()

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      5,
			InitialBackoffMs: 100,
			MaxBackoffMs:     1000,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/missing.ndjson", "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error
	assert.Error(t, err, "Import should fail with 404")
	assert.Contains(t, err.Error(), "404", "Error should mention HTTP status")

	// Verify import step failed
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status, "Import step should be failed")

	// 404 is non-transient
	assert.Equal(t, models.ErrorTypeNonTransient, importStep.LastError.Type,
		"404 should be non-transient")
}

// TestPipelineImportError_HTTP500WithRetry verifies retry behavior for 500 errors
func TestPipelineImportError_HTTP500WithRetry(t *testing.T) {
	attempts := 0
	maxAttempts := 3

	// Create server that returns 500 for all attempts
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("Internal Server Error"))
	}))
	defer server.Close()

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      maxAttempts,
			InitialBackoffMs: 10,
			MaxBackoffMs:     100,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.NewHTTPClient(2*time.Second, config.Retry, models.TLSConfig{}, logger)

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/error.ndjson", "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error after retries
	assert.Error(t, err, "Import should fail after max retries")
	assert.Contains(t, err.Error(), "500", "Error should mention HTTP status")

	// Verify retries were attempted (HTTP client retries internally)
	assert.GreaterOrEqual(t, attempts, maxAttempts,
		"Should attempt download at least max_attempts times")

	// Verify import step failed
	// Note: After HTTP client exhausts retries, the pipeline layer sees it as a final failure
	// The HTTP client DID classify it as transient and retry, but after all retries fail,
	// the pipeline marks it as failed
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status)
}

// TestPipelineImportError_InvalidLocalPath verifies error handling for invalid local paths
func TestPipelineImportError_InvalidLocalPath(t *testing.T) {
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")
	invalidPath := filepath.Join(tempDir, "nonexistent", "directory")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepLocalImport}, // Local import for directory input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 100,
			MaxBackoffMs:     1000,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	// Create job with invalid path
	job, err := pipeline.CreateJob(models.GenerateJobID(), invalidPath, "", config, logger)
	require.NoError(t, err, "Job creation should succeed")
	assert.Equal(t, models.InputTypeLocal, job.InputType, "Input type should be local")

	// Start and execute
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error
	assert.Error(t, err, "Import should fail for nonexistent directory")
	assert.Contains(t, err.Error(), "does not exist", "Error should mention nonexistent path")

	// Verify step failed with non-transient error
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status)
	assert.Equal(t, models.ErrorTypeNonTransient, importStep.LastError.Type,
		"File not found should be non-transient")
}

// TestPipelineImportError_EmptyDirectory verifies error handling for directories with no FHIR files
func TestPipelineImportError_EmptyDirectory(t *testing.T) {
	tempDir := t.TempDir()
	emptyDir := filepath.Join(tempDir, "empty")
	jobsDir := filepath.Join(tempDir, "jobs")

	// Create empty directory
	require.NoError(t, os.MkdirAll(emptyDir, 0755))

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepLocalImport}, // Local import for directory input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 100,
			MaxBackoffMs:     1000,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), emptyDir, "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error
	assert.Error(t, err, "Import should fail for empty directory")
	assert.Contains(t, err.Error(), "no FHIR NDJSON files", "Error should mention no FHIR files")

	// Verify step failed
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status)
	assert.Equal(t, models.ErrorTypeNonTransient, importStep.LastError.Type)
}

// TestPipelineImportError_PathIsFile verifies error handling when path is a file, not directory
func TestPipelineImportError_PathIsFile(t *testing.T) {
	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "file.txt")
	jobsDir := filepath.Join(tempDir, "jobs")

	// Create a file instead of directory
	require.NoError(t, os.WriteFile(filePath, []byte("test"), 0644))

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepLocalImport}, // Local import for file/directory input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 100,
			MaxBackoffMs:     1000,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), filePath, "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify error
	assert.Error(t, err, "Import should fail when path is a file")
	assert.Contains(t, err.Error(), "directory", "Error should mention directory issue")

	// Verify step failed
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status)
}

// TestPipelineImportError_NetworkTimeout verifies timeout handling
func TestPipelineImportError_NetworkTimeout(t *testing.T) {
	// Create server that delays response beyond timeout
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second) // Delay longer than client timeout
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"resourceType":"Patient"}`))
	}))
	defer server.Close()

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      2,
			InitialBackoffMs: 10,
			MaxBackoffMs:     100,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	// Create HTTP client with short timeout
	httpClient := services.NewHTTPClient(1*time.Second, config.Retry, models.TLSConfig{}, logger)

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/slow.ndjson", "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	// Verify timeout error
	assert.Error(t, err, "Import should fail with timeout")

	// Verify step failed with transient error (timeouts are retryable)
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, importStep.Status)
	assert.Equal(t, models.ErrorTypeTransient, importStep.LastError.Type,
		"Timeout errors should be transient")
}

// TestPipelineImportError_StatePersistence verifies failed job state is persisted correctly
func TestPipelineImportError_StatePersistence(t *testing.T) {
	// Create server that always fails
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("Bad Request"))
	}))
	defer server.Close()

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      3,
			InitialBackoffMs: 10,
			MaxBackoffMs:     100,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	// Execute import
	job, _ := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/bad.ndjson", "", config, logger)
	startedJob := pipeline.StartJob(job)
	importedJob, err := runImportStep(startedJob, logger, httpClient, false)

	assert.Error(t, err)

	// RunStep records only step-level failure; the caller records the job-level
	// failure that gets persisted, exactly as the automatic RunLoop does via FailJob.
	importedJob = pipeline.FailJob(importedJob, err.Error())

	// Save failed job state
	require.NoError(t, pipeline.UpdateJob(jobsDir, importedJob))

	// Reload job from disk
	reloadedJob, err := pipeline.LoadJob(jobsDir, job.JobID)
	require.NoError(t, err, "Should reload failed job from disk")

	// Verify error state persisted
	assert.Equal(t, importedJob.Status, reloadedJob.Status, "Status should be persisted")
	assert.NotEmpty(t, reloadedJob.ErrorMessage, "Error message should be persisted")

	reloadedImportStep, _ := models.GetStepByName(*reloadedJob, models.StepName(reloadedJob.CurrentStep))
	assert.Equal(t, models.StepStatusFailed, reloadedImportStep.Status, "Step status should be persisted")
	assert.NotNil(t, reloadedImportStep.LastError, "Error details should be persisted")
	assert.Equal(t, models.ErrorTypeNonTransient, reloadedImportStep.LastError.Type,
		"Error type should be persisted")
}

// TestPipelineImportError_PartialDownloadCleanup verifies that the import step
// removes the partial file when the connection drops during the download.
func TestPipelineImportError_PartialDownloadCleanup(t *testing.T) {
	var requests atomic.Int32
	// The server promises more bytes than it sends, then closes the connection.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", "10000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"resourceType":"Patient","id":"1"}
{"resourceType":"Patient","id":"2"}`))
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	}))
	defer server.Close()

	// Setup
	tempDir := t.TempDir()
	jobsDir := filepath.Join(tempDir, "jobs")

	config := models.ProjectConfig{
		JobsDir: jobsDir,
		Pipeline: models.PipelineConfig{
			EnabledSteps: []models.StepName{models.StepHttpImport}, // HTTP import for URL input
		},
		Retry: models.RetryConfig{
			MaxAttempts:      2,
			InitialBackoffMs: 10,
			MaxBackoffMs:     100,
		},
	}

	logger := lib.NewLogger(lib.LogLevelInfo)
	httpClient := services.DefaultHTTPClient()

	job, _ := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/partial.ndjson", "", config, logger)
	startedJob := pipeline.StartJob(job)
	_, err := runImportStep(startedJob, logger, httpClient, false)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to download", "the download must fail during the body")
	assert.GreaterOrEqual(t, requests.Load(), int32(1), "the server must receive the request")

	// Verify no partial files remain
	importDir := services.GetJobOutputDir(jobsDir, job.JobID, models.StepName(job.CurrentStep))
	files, _ := filepath.Glob(filepath.Join(importDir, "*.ndjson"))
	assert.Empty(t, files, "No partial files should remain after failed download")
}

// A local file that ends early, or has a message with words like "timeout",
// is not a network failure: retrying the same file gives the same error.
func TestPipelineImportError_LocalFileErrorsAreNonTransient(t *testing.T) {
	tests := []struct {
		name     string
		fileName string
	}{
		{name: "truncated compressed file", fileName: "Patient.ndjson.zst"},
		{name: "file name contains network words", fileName: "timeout-eof-connection-reset.ndjson.zst"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tempDir := t.TempDir()
			sourceDir := filepath.Join(tempDir, "source")
			require.NoError(t, os.MkdirAll(sourceDir, 0o755))

			path := filepath.Join(sourceDir, tt.fileName)
			writer, err := lib.CreateCompressedFileWriter(path, "default")
			require.NoError(t, err)
			for i := 0; i < 2000; i++ {
				_, err = fmt.Fprintf(writer, "{\"resourceType\":\"Patient\",\"id\":\"%d\",\"note\":\"%d\"}\n", i, i*7919)
				require.NoError(t, err)
			}
			require.NoError(t, writer.Close())
			info, err := os.Stat(path)
			require.NoError(t, err)
			require.NoError(t, os.Truncate(path, info.Size()/2))

			config := models.ProjectConfig{
				JobsDir:  filepath.Join(tempDir, "jobs"),
				Pipeline: models.PipelineConfig{EnabledSteps: []models.StepName{models.StepLocalImport}},
			}
			logger := lib.NewLogger(lib.LogLevelError)
			job, err := pipeline.CreateJob(models.GenerateJobID(), sourceDir, "", config, logger)
			require.NoError(t, err)

			importedJob, err := runImportStep(pipeline.StartJob(job), logger, services.DefaultHTTPClient(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.fileName, "the error message names the file")
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "the cause is a bare end of stream, not a network error")
			importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
			assert.Equal(t, models.StepStatusFailed, importStep.Status)
			require.NotNil(t, importStep.LastError)
			assert.Equal(t, models.ErrorTypeNonTransient, importStep.LastError.Type)
		})
	}
}

// A body that ends early means the connection broke; a later try can succeed.
func TestPipelineImportError_TruncatedHTTPBodyIsTransient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n{\"resourceType\":\"Pat")
		_ = buf.Flush()
	}))
	defer server.Close()

	tempDir := t.TempDir()
	config := models.ProjectConfig{
		JobsDir:  filepath.Join(tempDir, "jobs"),
		Pipeline: models.PipelineConfig{EnabledSteps: []models.StepName{models.StepHttpImport}},
	}
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(2*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)
	job, err := pipeline.CreateJob(models.GenerateJobID(), server.URL+"/Patient.ndjson", "", config, logger)
	require.NoError(t, err)

	importedJob, err := runImportStep(pipeline.StartJob(job), logger, httpClient, false)

	require.Error(t, err)
	importStep, _ := models.GetStepByName(*importedJob, models.StepName(importedJob.CurrentStep))
	require.NotNil(t, importStep.LastError)
	assert.Equal(t, models.ErrorTypeTransient, importStep.LastError.Type)
}
