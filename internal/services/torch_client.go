package services

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/ui"
)

// TORCHClient handles communication with TORCH server for CRTDL-based data extraction
// Per contracts/torch-api.md
type TORCHClient struct {
	config     models.TORCHConfig
	httpClient *HTTPClient
	// downloadClient streams extraction files without a whole-request deadline;
	// stallTimeout bounds inactivity during that stream. Submit/poll/availability
	// use httpClient, which has the TORCH request timeout.
	downloadClient *http.Client
	stallTimeout   time.Duration
	logger         *lib.Logger
	// Optional. Not on the Extractor interface, so a caller reaches it
	// through the ProgressReporter type assertion.
	progressHandler func(TORCHProgress)
	jobSummary      *TORCHJobSummary
	// cohortJob hides the completion manifest, because TORCH puts the
	// patient IDs of the request into it.
	cohortJob bool
}

// MarkCohortJob tells the client that the job sends a cohort to TORCH.
func (c *TORCHClient) MarkCohortJob() {
	c.cohortJob = true
}

// SetProgressHandler registers a function that receives extraction progress
// each time the reported progress changes during polling.
func (c *TORCHClient) SetProgressHandler(fn func(TORCHProgress)) {
	c.progressHandler = fn
}

// defaultDownloadStallTimeout applies when TORCHConfig.DownloadStallTimeout is
// unset (e.g. a client built directly in tests), keeping downloads bounded.
const defaultDownloadStallTimeout = 60 * time.Second

// TORCHExtractionRequest represents the FHIR Parameters resource for extraction submission
type TORCHExtractionRequest struct {
	ResourceType string           `json:"resourceType"`
	Parameter    []TORCHParameter `json:"parameter"`
}

// TORCHParameter represents a parameter in the FHIR Parameters resource
type TORCHParameter struct {
	Name              string `json:"name"`
	ValueBase64Binary string `json:"valueBase64Binary,omitempty"`
	ValueString       string `json:"valueString,omitempty"`
}

// TORCHExtractionResult represents the FHIR Parameters response with extraction results
type TORCHExtractionResult struct {
	ResourceType string                 `json:"resourceType"`
	Parameter    []TORCHResultParameter `json:"parameter"`
}

// TORCHResultParameter represents an output parameter containing file URLs
type TORCHResultParameter struct {
	Name string            `json:"name"`
	Part []TORCHResultPart `json:"part,omitempty"`
}

// TORCHResultPart represents a part of an output parameter (e.g., file URL)
type TORCHResultPart struct {
	Name     string `json:"name"`
	ValueURL string `json:"valueUrl,omitempty"`
}

// TORCHSimpleResponse represents the simplified TORCH response format (non-FHIR)
// This is the actual format returned by TORCH server
type TORCHSimpleResponse struct {
	RequiresAccessToken bool                `json:"requiresAccessToken"`
	Output              []TORCHSimpleOutput `json:"output"`
}

// TORCHSimpleOutput represents a single output file in the simplified format
type TORCHSimpleOutput struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// OperationOutcome represents a FHIR OperationOutcome resource used for progress diagnostics
type OperationOutcome struct {
	ResourceType string                  `json:"resourceType"`
	Issue        []OperationOutcomeIssue `json:"issue"`
}

// OperationOutcomeIssue represents an issue within an OperationOutcome
type OperationOutcomeIssue struct {
	Severity    string `json:"severity"`
	Code        string `json:"code"`
	Diagnostics string `json:"diagnostics"`
}

// TORCHError represents errors from TORCH operations
type TORCHError struct {
	Operation  string // "submit", "poll", "download"
	StatusCode int
	Message    string
	ErrorType  models.ErrorType
	Cause      error
}

func (e *TORCHError) Error() string {
	return fmt.Sprintf("TORCH %s error: HTTP %d: %s", e.Operation, e.StatusCode, e.Message)
}

func (e *TORCHError) Unwrap() error { return e.Cause }

// IsRetryable returns true if this error should be retried
func (e *TORCHError) IsRetryable() bool {
	return e.ErrorType == models.ErrorTypeTransient
}

// hiddenBodyText replaces a response body of TORCH that can contain the
// patient IDs of a cohort.
const hiddenBodyText = "aether does not show the response body because it can contain patient IDs"

// safeErrorAnswer returns the text of an error answer of TORCH for a log or an
// error. TORCH can copy text of the FHIR server into the answer, so only the
// severity and the code of each issue of an OperationOutcome stay.
func safeErrorAnswer(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var outcome OperationOutcome
	if err := json.Unmarshal(body, &outcome); err != nil || outcome.ResourceType != "OperationOutcome" || len(outcome.Issue) == 0 {
		return hiddenBodyText
	}
	issues := make([]string, 0, len(outcome.Issue))
	for _, issue := range outcome.Issue {
		issues = append(issues, issue.Severity+"/"+issue.Code)
	}
	return "OperationOutcome: " + strings.Join(issues, ", ") + "; " + hiddenBodyText
}

// cohortRejectionMessage replaces the response body when TORCH rejects a
// request that carries patient IDs.
const cohortRejectionMessage = "TORCH rejected the extraction request; aether does not show the response body because it can contain patient IDs"

// ErrExtractionTimeout is returned when extraction polling exceeds configured timeout
var ErrExtractionTimeout error = &retryableError{msg: "TORCH extraction timeout exceeded"}

type retryableError struct{ msg string }

func (e *retryableError) Error() string { return e.msg }

func (e *retryableError) IsRetryable() bool { return true }

// ErrHandleDead is returned from polling when the status endpoint reports the
// job handle no longer exists (404 Not Found or 410 Gone). The caller should
// clear the stored handle and re-submit a fresh extraction.
var ErrHandleDead = fmt.Errorf("TORCH job handle is gone (404 or 410)")

// ErrInvalidCRTDL is returned when CRTDL file is malformed
var ErrInvalidCRTDL = fmt.Errorf("invalid CRTDL file")

// NewTORCHClient creates a new TORCH client with the given configuration
func NewTORCHClient(config models.TORCHConfig, httpClient *HTTPClient, logger *lib.Logger) *TORCHClient {
	stallTimeout := config.DownloadStallTimeout
	if stallTimeout <= 0 {
		stallTimeout = defaultDownloadStallTimeout
	}

	return &TORCHClient{
		config:         config,
		httpClient:     httpClient.withTimeout(config.EffectiveRequestTimeout()),
		downloadClient: httpClient.newDownloadClient(stallTimeout),
		stallTimeout:   stallTimeout,
		logger:         logger,
	}
}

// CohortJobMarker is an Extractor that hides the patient IDs that TORCH
// returns for a job with a cohort. It is not on the Extractor interface, so a
// caller reaches it through a type assertion. The import step stops a job with
// a cohort if its client does not satisfy CohortJobMarker.
type CohortJobMarker interface {
	MarkCohortJob()
}

// Extractor is the seam the TORCH client satisfies so the import step can be
// tested against a fake adapter.
type Extractor interface {
	SubmitExtraction(crtdlPath string, patientIDs []string) (string, error)
	PollExtractionStatus(extractionURL string, showProgress bool) ([]string, error)
	DownloadExtractionFiles(fileURLs []string, destinationDir string, showProgress, compress bool, compressionLevel string) ([]models.FHIRDataFile, error)
}

var _ Extractor = (*TORCHClient)(nil)

// SubmitExtraction submits a CRTDL file for extraction to TORCH server
// Returns the Content-Location URL for polling extraction status
// Per TORCH API: POST /fhir/$extract-data with base64-encoded CRTDL
func (c *TORCHClient) SubmitExtraction(crtdlPath string, patientIDs []string) (string, error) {
	c.logger.Info("Submitting CRTDL extraction to TORCH", submitLogArgs(crtdlPath, c.config.BaseURL, patientIDs)...)

	// Encode CRTDL to base64
	base64Content, err := c.encodeCRTDLToBase64(crtdlPath)
	if err != nil {
		return "", fmt.Errorf("failed to encode CRTDL: %w", err)
	}

	// Build FHIR Parameters request
	jsonBody, err := json.Marshal(buildExtractionRequest(base64Content, patientIDs))
	if err != nil {
		return "", fmt.Errorf("failed to marshal request: %w", err)
	}

	c.logger.Debug("TORCH extraction request", "body_size", len(jsonBody))

	req, err := c.newSubmitRequest(jsonBody)
	if err != nil {
		return "", err
	}

	// Send request without retry: $extract-data is a non-idempotent job
	// creation, so a retried timeout could spawn a duplicate extraction.
	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		c.logger.Error("TORCH submission failed", "error", err)
		return "", &TORCHError{
			Operation:  "submit",
			StatusCode: 0,
			Message:    err.Error(),
			ErrorType:  models.ErrorTypeTransient,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	// Check for errors
	if resp.StatusCode >= 400 {
		return "", c.submitRejection(resp, len(patientIDs) > 0)
	}

	// Extract Content-Location header
	contentLocation := resp.Header.Get("Content-Location")
	if contentLocation == "" {
		return "", fmt.Errorf("TORCH server did not return Content-Location header")
	}

	// Ensure URL is absolute (handle relative URLs from TORCH)
	contentLocation = makeAbsoluteURL(c.config.BaseURL, contentLocation, c.logger)
	c.logger.Info("TORCH extraction submitted successfully", "extraction_url", contentLocation)

	return contentLocation, nil
}

func submitLogArgs(crtdlPath, baseURL string, patientIDs []string) []any {
	logArgs := []any{"file", crtdlPath, "server", baseURL}
	if len(patientIDs) > 0 {
		logArgs = append(logArgs, "patient_ids", len(patientIDs))
	}
	return logArgs
}

func buildExtractionRequest(base64Content string, patientIDs []string) TORCHExtractionRequest {
	requestBody := TORCHExtractionRequest{
		ResourceType: "Parameters",
		Parameter: []TORCHParameter{
			{
				Name:              "crtdl",
				ValueBase64Binary: base64Content,
			},
		},
	}
	// A patient parameter makes TORCH skip the cohort selection of the CRTDL.
	for _, id := range patientIDs {
		requestBody.Parameter = append(requestBody.Parameter, TORCHParameter{Name: "patient", ValueString: id})
	}
	return requestBody
}

func (c *TORCHClient) newSubmitRequest(jsonBody []byte) (*http.Request, error) {
	url := c.config.BaseURL + "/fhir/$extract-data"

	req, err := http.NewRequest("POST", url, strings.NewReader(string(jsonBody)))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/fhir+json")
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return nil, fmt.Errorf("failed to add auth header: %w", err)
	}
	return req, nil
}

// submitRejection builds the error for a rejected submission. With a cohort,
// it omits the response body because the body can echo patient IDs.
func (c *TORCHClient) submitRejection(resp *http.Response, hasCohort bool) *TORCHError {
	logArgs := []any{"status_code", resp.StatusCode, "status", resp.Status}
	message := cohortRejectionMessage
	if !hasCohort {
		bodyBytes, _ := io.ReadAll(resp.Body)
		message = string(bodyBytes)
		logArgs = append(logArgs, "error_body", message)
	}
	c.logger.Error("TORCH submission returned error", logArgs...)

	return &TORCHError{
		Operation:  "submit",
		StatusCode: resp.StatusCode,
		Message:    message,
		ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
	}
}

// JobIDFromStatusURL returns the TORCH job ID — the last path segment of a
// status / Content-Location URL (e.g. ".../fhir/__status/{jobId}") — or "" if
// none can be parsed. The job ID is the handle aether persists to re-attach.
func JobIDFromStatusURL(statusURL string) string {
	trimmed := strings.TrimRight(statusURL, "/")
	if trimmed == "" {
		return ""
	}

	if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
		trimmed = strings.TrimRight(u.Path, "/")
	}

	base := path.Base(trimmed)
	if base == "." || base == "/" {
		return ""
	}
	return base
}

// SubmitExtractionWithContent submits already-encoded CRTDL content for extraction to TORCH server.
// This is used when CRTDL preprocessing has enriched the document in-memory.
// Returns the Content-Location URL for polling extraction status.
// Per TORCH API: POST /fhir/$extract-data with base64-encoded CRTDL
func (c *TORCHClient) SubmitExtractionWithContent(crtdlContent []byte) (string, error) {
	c.logger.Info("Submitting enriched CRTDL extraction to TORCH", "content_size", len(crtdlContent), "server", c.config.BaseURL)

	if len(crtdlContent) == 0 {
		return "", fmt.Errorf("CRTDL content is empty")
	}

	// Validate it's valid JSON
	var crtdl map[string]any
	if err := json.Unmarshal(crtdlContent, &crtdl); err != nil {
		return "", fmt.Errorf("CRTDL content is not valid JSON: %w", err)
	}

	// Encode to base64
	base64Content := base64.StdEncoding.EncodeToString(crtdlContent)

	c.logger.Debug("Encoded CRTDL content to base64",
		"original_size", len(crtdlContent),
		"encoded_size", len(base64Content))

	// Build FHIR Parameters request
	requestBody := TORCHExtractionRequest{
		ResourceType: "Parameters",
		Parameter: []TORCHParameter{
			{
				Name:              "crtdl",
				ValueBase64Binary: base64Content,
			},
		},
	}

	jsonBody, err := json.Marshal(requestBody)
	if err != nil {
		return "", fmt.Errorf("failed to marshal request: %w", err)
	}

	c.logger.Debug("TORCH extraction request", "body_size", len(jsonBody))

	// Construct URL
	url := c.config.BaseURL + "/fhir/$extract-data"

	// Create HTTP request with authentication
	req, err := http.NewRequest("POST", url, strings.NewReader(string(jsonBody)))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return "", fmt.Errorf("failed to add auth header: %w", err)
	}

	// Send request without retry: $extract-data is a non-idempotent job
	// creation, so a retried timeout could spawn a duplicate extraction.
	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		c.logger.Error("TORCH submission failed", "error", err)
		return "", &TORCHError{
			Operation:  "submit",
			StatusCode: 0,
			Message:    err.Error(),
			ErrorType:  models.ErrorTypeTransient,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	// Check for errors
	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		errorType := lib.ClassifyHTTPError(resp.StatusCode)

		c.logger.Error("TORCH submission returned error",
			"status_code", resp.StatusCode,
			"status", resp.Status,
			"error_body", string(bodyBytes))

		return "", &TORCHError{
			Operation:  "submit",
			StatusCode: resp.StatusCode,
			Message:    string(bodyBytes),
			ErrorType:  errorType,
		}
	}

	// Extract Content-Location header
	contentLocation := resp.Header.Get("Content-Location")
	if contentLocation == "" {
		return "", fmt.Errorf("TORCH server did not return Content-Location header")
	}

	// Ensure URL is absolute (handle relative URLs from TORCH)
	contentLocation = makeAbsoluteURL(c.config.BaseURL, contentLocation, c.logger)
	c.logger.Info("TORCH extraction submitted successfully", "extraction_url", contentLocation)

	return contentLocation, nil
}

// PollExtractionStatus polls the extraction status URL until completion or timeout
// Returns the list of file URLs when extraction is complete
// Per TORCH API: GET Content-Location URL until HTTP 200, handle HTTP 202 as in-progress
// Uses spinner for polling (duration unknown until extraction completes)
func (c *TORCHClient) PollExtractionStatus(extractionURL string, showProgress bool) (fileURLs []string, err error) {
	c.logger.Info("Polling TORCH extraction status", "url", extractionURL)
	c.jobSummary = nil

	// Setup polling configuration
	pollConfig := NewPollConfig(c.config)

	// Start spinner for polling (duration unknown).
	// UpdateMessage during polling overwrites the spinner's description with the
	// most recent TORCH progress diagnostic, which can be a stale in-progress
	// value (e.g., "cohort Size: 0") by the time the extraction completes. The
	// deferred Stop is therefore primed with a definitive final message based on
	// the actual outcome before the named return values are observed.
	var spinner *ui.Spinner
	if showProgress {
		spinner = ui.NewSpinner("Waiting for TORCH extraction to complete")
		spinner.Start()
		defer func() {
			if err == nil {
				spinner.UpdateMessage(fmt.Sprintf("TORCH extraction complete (%s)", filesLabel(len(fileURLs))))
			} else {
				spinner.UpdateMessage("TORCH extraction failed")
			}
			spinner.Stop(err == nil)
		}()
	}

	var lastDiagnostics string
	var lastProgressKey string
	// An empty jobID means the Task API is out of reach, either because the
	// status URL carries no id or because the server answered that it has no
	// usable Task. Either way, stop asking.
	jobID := JobIDFromStatusURL(extractionURL)

	for {
		// Check timeout
		if pollConfig.CheckTimeout() {
			c.logger.Error("TORCH extraction timeout",
				"duration", pollConfig.GetElapsedTime(),
				"timeout", pollConfig.Timeout,
				"polls", pollConfig.PollCount)
			return nil, ErrExtractionTimeout
		}

		pollConfig.IncrementPollCount()
		c.logger.Debug("Polling TORCH extraction", "attempt", pollConfig.PollCount, "interval", pollConfig.PollInterval)

		// Create poll request with authentication
		req, reqErr := createPollRequest(extractionURL, c)
		if reqErr != nil {
			return nil, fmt.Errorf("failed to create poll request: %w", reqErr)
		}

		// Send request (single attempt; the poll loop owns the retry cadence)
		resp, doErr := c.httpClient.DoOnce(req)
		if doErr != nil {
			if lib.IsPermanentConnectError(doErr) {
				c.logger.Error("TORCH poll request cannot succeed", "error", doErr, "attempt", pollConfig.PollCount)
				return nil, fmt.Errorf("poll TORCH extraction: %w", doErr)
			}
			// Treat transient HTTP errors (timeouts, connection resets) as recoverable
			// during polling — the extraction may still be running on the server.
			// The overall extraction timeout provides the safety net.
			c.logger.Warn("TORCH poll request failed, will retry", "error", doErr, "attempt", pollConfig.PollCount)
			time.Sleep(pollConfig.PollInterval)
			pollConfig.UpdateInterval()
			continue
		}

		// Handle response
		outcome := c.handlePollResponse(resp)
		if outcome.err != nil {
			if outcome.retryable {
				time.Sleep(pollConfig.PollInterval)
				pollConfig.UpdateInterval()
				continue
			}
			return nil, outcome.err
		}

		// 200/202 are contact with a live job — reset the liveness window so a
		// long but responsive extraction never trips extraction_timeout.
		pollConfig.RecordContact()

		if outcome.complete {
			c.logger.Info("TORCH extraction completed", "polls", pollConfig.PollCount)
			return outcome.fileURLs, nil
		}

		// Prefer batch progress from the Task API; fall back to the
		// OperationOutcome diagnostics for servers without the progress
		// extension. Report only when the value changed.
		var progress *TORCHProgress
		if jobID != "" {
			supported := false
			if progress, supported = c.fetchJobProgressChecked(jobID); !supported {
				jobID = ""
			}
		}
		switch {
		case progress != nil:
			if key := progress.Summary(); key != lastProgressKey {
				c.logger.Info("TORCH extraction progress",
					"batches_completed", progress.BatchesCompleted,
					"batches_total", progress.BatchesTotal,
					"cohort_size", progress.CohortSize,
					"patients_done", progress.PatientsDone(),
					"active_batches", len(progress.ActiveBatches))
				if spinner != nil {
					spinner.UpdateMessage(progress.TerminalLine())
				}
				if c.progressHandler != nil {
					c.progressHandler(*progress)
				}
				lastProgressKey = key
			}
		case outcome.diagnostics != "" && outcome.diagnostics != lastDiagnostics:
			c.logger.Info("TORCH extraction progress", "diagnostics", outcome.diagnostics)
			if spinner != nil {
				spinner.UpdateMessage(outcome.diagnostics)
			}
			lastDiagnostics = outcome.diagnostics
		}

		// Still in progress - wait with exponential backoff
		time.Sleep(pollConfig.PollInterval)
		pollConfig.UpdateInterval()
	}
}

// filesLabel returns a singular/plural file label for a count.
func filesLabel(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// DownloadExtractionFiles downloads all NDJSON files from the extraction result
// Returns list of downloaded files with metadata
// Uses spinner for each file download (file size is unknown)
func (c *TORCHClient) DownloadExtractionFiles(fileURLs []string, destinationDir string, showProgress bool, compress bool, compressionLevel string) ([]models.FHIRDataFile, error) {
	c.logger.Info("Downloading TORCH extraction files",
		"file_count", len(fileURLs),
		"destination", destinationDir)

	if len(fileURLs) == 0 {
		c.logger.Warn("No files to download from TORCH extraction")
		return []models.FHIRDataFile{}, nil
	}

	if err := os.MkdirAll(destinationDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create destination directory: %w", err)
	}

	downloadedFiles := []models.FHIRDataFile{}

	for i, fileURL := range fileURLs {
		c.logger.Debug("Downloading TORCH file", "index", i+1, "total", len(fileURLs), "url", fileURL)

		fileName := filepath.Base(fileURL)
		if fileName == "." || fileName == "/" {
			fileName = fmt.Sprintf("torch-batch-%d.ndjson", i+1)
		}

		if !strings.HasSuffix(fileName, ".ndjson") {
			fileName = fileName + ".ndjson"
		}

		outputFileName := lib.GetCompressedFilename(fileName, compress)
		destPath := filepath.Join(destinationDir, outputFileName)

		// Wait for file to become available (handles nginx eventual consistency)
		if err := c.waitForFileAvailability(fileURL); err != nil {
			c.logger.Error("File not available for download", "url", fileURL, "error", err)
			return nil, fmt.Errorf("file not available for download %s: %w", fileURL, err)
		}

		var spinner *ui.Spinner
		if showProgress {
			spinnerMsg := fmt.Sprintf("Downloading file %d/%d: %s", i+1, len(fileURLs), outputFileName)
			spinner = ui.NewSpinner(spinnerMsg)
			spinner.Start()
		}

		file, err := c.downloadFile(fileURL, destPath, compress, compressionLevel)

		if spinner != nil {
			spinner.Stop(err == nil)
		}

		if err != nil {
			c.logger.Error("Failed to download TORCH file", "url", fileURL, "error", err)
			return nil, fmt.Errorf("failed to download file %s: %w", fileURL, err)
		}

		downloadedFiles = append(downloadedFiles, file)
		c.logger.Info("Downloaded TORCH file",
			"file", outputFileName,
			"size", file.FileSize,
			"resources", file.LineCount,
			"compressed", compress)
	}

	c.logger.Info("All TORCH files downloaded successfully", "total_files", len(downloadedFiles))

	return downloadedFiles, nil
}

// errDownloadStalled marks a download aborted because no bytes arrived within
// the stall window, so the failure can be reported clearly rather than as a
// generic "context canceled".
var errDownloadStalled error = &retryableError{msg: "download stalled: no data received within stall timeout"}

// stallGuardReader arms an inactivity watchdog before each read of the wrapped
// body. A read that blocks longer than the stall window lets the watchdog fire
// and cancel the request context, which unblocks the read with an error. This
// is what bounds a mid-body stall; no http.Transport setting does.
type stallGuardReader struct {
	body  io.Reader
	timer *time.Timer
	stall time.Duration
}

func (s *stallGuardReader) Read(p []byte) (int, error) {
	s.timer.Reset(s.stall)
	return s.body.Read(p)
}

// readErrorReader keeps the first read error that is not io.EOF, so that a read
// error of the body is told from a write error of the destination.
type readErrorReader struct {
	reader io.Reader
	err    error
}

func (r *readErrorReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && err != io.EOF && r.err == nil {
		r.err = err
	}
	return n, err
}

// downloadFile downloads a single file, retrying transient failures. The file
// GET is idempotent, so a fresh attempt is safe. A read error of the response
// body, a stall included, is transient and is retried; a write error of the
// local file is not. Retry cadence follows the shared client's config.
func (c *TORCHClient) downloadFile(fileURL, destPath string, compress bool, compressionLevel string) (models.FHIRDataFile, error) {
	retry := c.httpClient.retryConfig
	attempts := max(1, retry.MaxAttempts)

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		file, err := c.downloadFileOnce(fileURL, destPath, compress, compressionLevel)
		if err == nil {
			return file, nil
		}
		lastErr = err

		var torchErr *TORCHError
		if !errors.As(err, &torchErr) || !torchErr.IsRetryable() {
			return models.FHIRDataFile{}, err
		}

		if attempt < attempts-1 {
			c.logger.Warn("TORCH download attempt failed, retrying", "url", fileURL, "attempt", attempt+1, "error", err)
			time.Sleep(lib.CalculateBackoff(attempt, retry.InitialBackoffMs, retry.MaxBackoffMs))
		}
	}
	return models.FHIRDataFile{}, lastErr
}

// downloadFileOnce performs a single download attempt from URL to destination path.
func (c *TORCHClient) downloadFileOnce(fileURL, destPath string, compress bool, compressionLevel string) (models.FHIRDataFile, error) {
	// The stall watchdog aborts the download by cancelling this context.
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	req, err := http.NewRequestWithContext(ctx, "GET", fileURL, nil)
	if err != nil {
		return models.FHIRDataFile{}, fmt.Errorf("failed to create download request: %w", err)
	}

	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return models.FHIRDataFile{}, fmt.Errorf("failed to add auth header: %w", err)
	}
	req.Header.Set("Accept", "application/fhir+ndjson")

	resp, err := c.downloadClient.Do(req)
	if err != nil {
		return models.FHIRDataFile{}, &TORCHError{
			Operation:  "download",
			StatusCode: 0,
			Message:    err.Error(),
			ErrorType:  models.ErrorTypeTransient,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	// Arm the inactivity watchdog before touching the body — downloadClient has
	// no whole-request deadline, so an error body that stalls mid-stream (a
	// proxy that flushes 4xx/5xx headers then goes silent) must be bounded too,
	// not just the success copy. Each read of guardedBody re-arms the timer.
	timer := time.AfterFunc(c.stallTimeout, func() { cancel(errDownloadStalled) })
	defer timer.Stop()
	guardedBody := &stallGuardReader{body: resp.Body, timer: timer, stall: c.stallTimeout}

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(guardedBody)
		errorType := lib.ClassifyHTTPError(resp.StatusCode)

		return models.FHIRDataFile{}, &TORCHError{
			Operation:  "download",
			StatusCode: resp.StatusCode,
			Message:    safeErrorAnswer(bodyBytes),
			ErrorType:  errorType,
		}
	}

	destFile, err := os.Create(destPath)
	if err != nil {
		return models.FHIRDataFile{}, fmt.Errorf("failed to create destination file: %w", err)
	}

	var writer io.WriteCloser = destFile
	if compress {
		compWriter, err := lib.CreateCompressedWriter(destFile, compressionLevel)
		if err != nil {
			_ = destFile.Close()
			return models.FHIRDataFile{}, fmt.Errorf("failed to create compressed writer: %w", err)
		}
		writer = compWriter
	}

	source := &readErrorReader{reader: guardedBody}
	bytesWritten, err := io.Copy(writer, source)

	// The compressed writer holds data in a buffer, so a write failure can
	// surface at close time. Keep every close error, not just the first.
	err = errors.Join(err, writer.Close())
	if compress {
		err = errors.Join(err, destFile.Close())
	}

	if err != nil {
		_ = os.Remove(destPath)
		if source.err != nil {
			readErr := source.err
			// A cancelled context surfaces as a generic read error; recover the
			// stall cause so the caller sees why the download aborted.
			if cause := context.Cause(ctx); errors.Is(cause, errDownloadStalled) {
				readErr = cause
			}
			return models.FHIRDataFile{}, &TORCHError{
				Operation: "download",
				Message:   "failed to read response body: " + readErr.Error(),
				ErrorType: models.ErrorTypeTransient,
				Cause:     readErr,
			}
		}
		return models.FHIRDataFile{}, fmt.Errorf("failed to write file: %w", err)
	}

	fileInfo, statErr := os.Stat(destPath)
	var fileSize int64
	if statErr == nil {
		fileSize = fileInfo.Size()
	} else {
		fileSize = bytesWritten
	}

	fileName := filepath.Base(destPath)

	lineCount, countErr := lib.CountResourcesInFile(destPath)
	if countErr != nil {
		c.logger.Warn("Failed to count resources, the resource count is incomplete", "file", fileName, "counted", lineCount, "error", countErr)
	}

	return models.FHIRDataFile{
		FileName:   fileName,
		FilePath:   fileName, // Relative to job directory
		FileSize:   fileSize,
		SourceStep: models.StepTorchImport,
		LineCount:  lineCount,
		CreatedAt:  lib.GetFileModTime(destPath),
	}, nil
}

// capabilityCheckTimeout is shorter than the TORCH request timeout: a start
// check must fail fast.
const capabilityCheckTimeout = 5 * time.Second

// CheckCapabilityStatement reads the TORCH CapabilityStatement to find a wrong
// base URL or wrong credentials before a run starts.
func (c *TORCHClient) CheckCapabilityStatement() error {
	checkURL := c.config.BaseURL + "/fhir/metadata"
	resp, err := c.fetchMetadata(checkURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := checkMetadataStatus(checkURL, resp.StatusCode); err != nil {
		return err
	}
	statement, err := decodeCapabilityStatement(checkURL, resp)
	if err != nil {
		return err
	}

	if !strings.Contains(strings.ToLower(statement.Software.Name), "torch") {
		c.logger.Warn("Server at TORCH base URL does not identify as TORCH",
			"url", checkURL, "software_name", statement.Software.Name)
	}

	return nil
}

// fetchMetadata sends one authenticated GET to checkURL, without retries.
func (c *TORCHClient) fetchMetadata(checkURL string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, checkURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create metadata request: %w", err)
	}
	// The OAuth token request goes through the retry loop of the client, so
	// one attempt keeps the complete check inside the time limit.
	client := c.httpClient.withTimeout(capabilityCheckTimeout)
	client.retryConfig.MaxAttempts = 1
	if err := client.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return nil, fmt.Errorf("TORCH authentication failed at %s: failed to add auth header: %w", checkURL, err)
	}

	resp, err := client.DoOnce(req)
	if err != nil {
		return nil, fmt.Errorf("TORCH unreachable at %s: %w", checkURL, err)
	}
	return resp, nil
}

func checkMetadataStatus(checkURL string, status int) error {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return fmt.Errorf("TORCH authentication failed at %s: HTTP %d", checkURL, status)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("TORCH metadata check failed at %s: HTTP %d", checkURL, status)
	}
	return nil
}

func decodeCapabilityStatement(checkURL string, resp *http.Response) (capabilityStatement, error) {
	var statement capabilityStatement
	if err := json.NewDecoder(resp.Body).Decode(&statement); err != nil || statement.ResourceType != "CapabilityStatement" {
		return statement, fmt.Errorf("TORCH metadata check failed at %s: HTTP %d: body is not a CapabilityStatement", checkURL, resp.StatusCode)
	}
	return statement, nil
}

// encodeCRTDLToBase64 reads CRTDL file and encodes it to base64
func (c *TORCHClient) encodeCRTDLToBase64(crtdlPath string) (string, error) {
	// Read CRTDL file
	crtdlContent, err := os.ReadFile(crtdlPath)
	if err != nil {
		return "", fmt.Errorf("failed to read CRTDL file: %w", err)
	}

	if len(crtdlContent) == 0 {
		return "", fmt.Errorf("CRTDL file is empty")
	}

	// Validate it's valid JSON
	var crtdl map[string]any
	if err := json.Unmarshal(crtdlContent, &crtdl); err != nil {
		return "", fmt.Errorf("CRTDL file is not valid JSON: %w", err)
	}

	// Encode to base64
	encoded := base64.StdEncoding.EncodeToString(crtdlContent)

	c.logger.Debug("Encoded CRTDL to base64",
		"original_size", len(crtdlContent),
		"encoded_size", len(encoded))

	return encoded, nil
}

// parseExtractionResult parses TORCH response and extracts file URLs
// Supports both FHIR Parameters format and TORCH's simplified format
func (c *TORCHClient) parseExtractionResult(responseBody []byte) ([]string, error) {
	// Log the raw response for debugging
	c.logger.Debug("Parsing TORCH extraction result", "body_length", len(responseBody))

	if len(responseBody) == 0 {
		return nil, fmt.Errorf("empty response body from TORCH server")
	}

	// First, check which format we're dealing with by looking for distinctive fields
	// Try parsing as FHIR Parameters format first (documented format)
	var fhirResult TORCHExtractionResult
	if err := json.Unmarshal(responseBody, &fhirResult); err == nil && fhirResult.ResourceType == "Parameters" {
		c.logger.Debug("Parsed FHIR Parameters format response")
		return c.extractURLsFromFHIRFormat(fhirResult), nil
	}

	// Try parsing as simplified TORCH format (actual format used by server)
	var simpleResult TORCHSimpleResponse
	if err := json.Unmarshal(responseBody, &simpleResult); err == nil {
		// Check if this looks like TORCH simple format by verifying it has the expected structure
		// We need to distinguish between actual TORCH simple format and random JSON that happens to parse
		var rawMap map[string]interface{}
		_ = json.Unmarshal(responseBody, &rawMap)

		// TORCH simple format should have "output" field at minimum
		if _, hasOutput := rawMap["output"]; hasOutput {
			// Valid TORCH simple format response - check if it has data
			if len(simpleResult.Output) > 0 {
				c.logger.Debug("Parsed TORCH simple format response", "file_count", len(simpleResult.Output))
				return c.extractURLsFromSimpleFormat(simpleResult), nil
			}

			// TORCH processed request but found no data - this is the actual error
			// Try to parse error details if available
			var detailedError struct {
				Error []map[string]interface{} `json:"error"`
			}
			_ = json.Unmarshal(responseBody, &detailedError)

			if len(detailedError.Error) > 0 {
				// TORCH reported specific errors
				return nil, fmt.Errorf("TORCH extraction completed but found no data (errors reported). Check CRTDL query criteria. Error details: %v", detailedError.Error)
			}

			// No output and no error - likely CRTDL matched no resources
			return nil, fmt.Errorf("TORCH extraction completed successfully but found no matching data. This usually means:\n" +
				"  1. The CRTDL query criteria matched no resources in the source system\n" +
				"  2. The time period specified in the CRTDL is outside available data range\n" +
				"  3. The patient/cohort identifiers in the CRTDL don't exist\n" +
				"Check your CRTDL file and verify the query parameters match available data in TORCH")
		}
	}

	// Invalid JSON or neither format matched
	var jsonErr error
	if err := json.Unmarshal(responseBody, &map[string]interface{}{}); err != nil {
		jsonErr = err
		return nil, fmt.Errorf("failed to parse extraction result (invalid JSON): %w. Response body: %s", jsonErr, c.manifestText(responseBody))
	}

	// Valid JSON but unexpected format
	return nil, fmt.Errorf("unexpected response format (expected FHIR Parameters or TORCH simple format). Response body: %s", c.manifestText(responseBody))
}

// manifestText returns the completion manifest for a log or an error. For a
// job with a cohort, it returns a fixed text instead.
func (c *TORCHClient) manifestText(body []byte) string {
	if c.cohortJob {
		return hiddenBodyText
	}
	return string(body)
}

// extractURLsFromSimpleFormat extracts file URLs from TORCH's simplified response format
func (c *TORCHClient) extractURLsFromSimpleFormat(result TORCHSimpleResponse) []string {
	fileURLs := []string{}
	for _, output := range result.Output {
		if output.URL != "" {
			// Ensure URL is absolute (handle relative URLs from TORCH)
			fileURLs = append(fileURLs, makeAbsoluteURL(c.config.BaseURL, output.URL, c.logger))
		}
	}
	c.logger.Debug("Extracted URLs from simple format", "file_count", len(fileURLs))
	return fileURLs
}

// extractURLsFromFHIRFormat extracts file URLs from FHIR Parameters format
func (c *TORCHClient) extractURLsFromFHIRFormat(result TORCHExtractionResult) []string {
	fileURLs := []string{}
	for _, param := range result.Parameter {
		if param.Name == "output" {
			for _, part := range param.Part {
				if part.Name == "url" && part.ValueURL != "" {
					// Ensure URL is absolute (handle relative URLs from TORCH)
					fileURLs = append(fileURLs, makeAbsoluteURL(c.config.BaseURL, part.ValueURL, c.logger))
				}
			}
		}
	}
	c.logger.Debug("Extracted URLs from FHIR format", "file_count", len(fileURLs))
	return fileURLs
}

// waitForFileAvailability waits until a file URL is available for download.
// Skips the check if FileReadyRetries <= 0 (zero-value means disabled).
func (c *TORCHClient) waitForFileAvailability(fileURL string) error {
	if c.config.FileReadyRetries <= 0 {
		return nil
	}

	interval := c.config.FileReadyInterval

	for attempt := 1; attempt <= c.config.FileReadyRetries; attempt++ {
		available, err := c.checkFileAvailable(fileURL)
		if err != nil {
			c.logger.Warn("File availability check error", "url", fileURL, "attempt", attempt, "error", err)
		}
		if available {
			c.logger.Debug("File is available", "url", fileURL, "attempt", attempt)
			return nil
		}

		if attempt < c.config.FileReadyRetries {
			c.logger.Debug("File not yet available, retrying", "url", fileURL, "attempt", attempt, "next_check_in", interval)
			time.Sleep(interval)
		}
	}

	return fmt.Errorf("file not available after %d retries: %s", c.config.FileReadyRetries, fileURL)
}

// checkFileAvailable checks if a file is available via HEAD request.
// Falls back to Range GET if HEAD returns 403, 404, or 405.
func (c *TORCHClient) checkFileAvailable(fileURL string) (bool, error) {
	req, err := http.NewRequest("HEAD", fileURL, nil)
	if err != nil {
		return false, fmt.Errorf("failed to create HEAD request: %w", err)
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return false, fmt.Errorf("failed to add auth header: %w", err)
	}

	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return resp.ContentLength > 0, nil
	case http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusNotFound:
		// HEAD not supported or file not found — fall back to Range request
		return c.checkFileAvailableWithRange(fileURL)
	default:
		return false, fmt.Errorf("unexpected status %d from HEAD request", resp.StatusCode)
	}
}

// checkFileAvailableWithRange checks file availability using a GET with Range header.
// Accepts 200 or 206 as successful responses.
func (c *TORCHClient) checkFileAvailableWithRange(fileURL string) (bool, error) {
	req, err := http.NewRequest("GET", fileURL, nil)
	if err != nil {
		return false, fmt.Errorf("failed to create Range GET request: %w", err)
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return false, fmt.Errorf("failed to add auth header: %w", err)
	}
	req.Header.Set("Range", "bytes=0-0")

	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()

	return resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent, nil
}

// makeAbsoluteURL converts a TORCH-returned URL to absolute using baseURL.
// Pure function (no client state) so it can be tested directly without an
// HTTP server. It dispatches on the input shape: absolute URLs pass through,
// path-relative URLs resolve against baseURL, and scheme-less host-prefixed
// URLs (the TORCH misconfiguration) inherit baseURL's scheme.
func makeAbsoluteURL(baseURL, rawURL string, logger *lib.Logger) string {
	if strings.Contains(rawURL, "://") {
		logger.Debug("Using absolute URL from TORCH", "url", rawURL)
		return rawURL
	}

	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" {
		logger.Warn("Cannot resolve TORCH URL: invalid BaseURL", "base", baseURL, "raw", rawURL)
		return rawURL
	}

	if strings.HasPrefix(rawURL, "/") {
		return resolvePathRelativeURL(base, rawURL, logger)
	}
	return prependBaseScheme(base, rawURL, logger)
}

// resolvePathRelativeURL resolves a path-relative URL ("/output/x.ndjson")
// against base. ResolveReference also collapses an accidental double-slash
// when base carries a trailing slash.
func resolvePathRelativeURL(base *url.URL, rawURL string, logger *lib.Logger) string {
	ref, err := url.Parse(rawURL)
	if err != nil {
		logger.Warn("Cannot parse path-relative TORCH URL, returning as-is", "raw", rawURL, "error", err)
		return rawURL
	}
	resolved := base.ResolveReference(ref).String()
	logger.Debug("Converted relative URL", "raw", rawURL, "absolute", resolved)
	return resolved
}

// prependBaseScheme recovers a scheme-less host-prefixed URL
// ("localhost:8080/output/x.ndjson") by prepending base's scheme.
func prependBaseScheme(base *url.URL, rawURL string, logger *lib.Logger) string {
	fixed := base.Scheme + "://" + rawURL
	logger.Warn("TORCH returned scheme-less URL, prepending BaseURL scheme", "raw", rawURL, "fixed", fixed)
	return fixed
}
