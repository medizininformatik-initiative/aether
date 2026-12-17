package models

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Validate checks if a PipelineJob has valid fields
func (j *PipelineJob) Validate() error {
	// Validate JobID (accepts both legacy UUID and new YYYYMMDD_HHMM_UUID format)
	if err := ValidateJobID(j.JobID); err != nil {
		return err
	}

	return runChecks(
		j.validateInputSourcePresent,
		j.validateHTTPInputSource,
		j.validateInputTypeAndStatus,
		j.validateCurrentStep,
		j.validateTotals,
	)
}

// runChecks runs the checks in order and returns the first error.
func runChecks(checks ...func() error) error {
	for _, check := range checks {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (j *PipelineJob) validateInputTypeAndStatus() error {
	if !IsValidInputType(j.InputType) {
		return fmt.Errorf("invalid input_type: %s", j.InputType)
	}
	if !IsValidJobStatus(j.Status) {
		return fmt.Errorf("invalid status: %s", j.Status)
	}
	return nil
}

func (j *PipelineJob) validateInputSourcePresent() error {
	// An empty source is valid when a CRTDL is attached, or when using
	// local_import with a config directory.
	if j.InputSource == "" {
		localFromConfig := j.InputType == InputTypeLocal && j.Config.Services.LocalImport.Dir != ""
		if j.CRTDLPath == "" && !localFromConfig {
			return errors.New("input_source is required")
		}
	}
	return nil
}

func (j *PipelineJob) validateHTTPInputSource() error {
	if j.InputType != InputTypeHTTP {
		return nil
	}
	if !strings.HasPrefix(j.InputSource, "http://") && !strings.HasPrefix(j.InputSource, "https://") {
		return errors.New("input_source must be a valid HTTP(S) URL when input_type is http_url")
	}
	if _, err := url.Parse(j.InputSource); err != nil {
		return fmt.Errorf("invalid input_source URL: %w", err)
	}
	return nil
}

func (j *PipelineJob) validateCurrentStep() error {
	if j.CurrentStep == "" {
		return nil
	}
	for _, step := range j.Steps {
		if string(step.Name) == j.CurrentStep {
			return nil
		}
	}
	return fmt.Errorf("current_step '%s' not found in job steps", j.CurrentStep)
}

func (j *PipelineJob) validateTotals() error {
	if j.TotalFiles < 0 {
		return errors.New("total_files cannot be negative")
	}
	if j.TotalBytes < 0 {
		return errors.New("total_bytes cannot be negative")
	}
	return nil
}

// Validate checks if a PipelineStep has valid fields
func (s *PipelineStep) Validate() error {
	// Validate step name is recognized
	if !IsValidStepName(s.Name) {
		return fmt.Errorf("invalid step name: %s", s.Name)
	}

	// Validate step status is recognized
	if !IsValidStepStatus(s.Status) {
		return fmt.Errorf("invalid step status: %s", s.Status)
	}

	// Validate FilesProcessed and BytesProcessed are non-negative
	if s.FilesProcessed < 0 {
		return errors.New("files_processed cannot be negative")
	}
	if s.BytesProcessed < 0 {
		return errors.New("bytes_processed cannot be negative")
	}

	// Validate StartedAt is set when status is in_progress or completed
	if (s.Status == StepStatusInProgress || s.Status == StepStatusCompleted) && s.StartedAt == nil {
		return errors.New("started_at must be set when step is in_progress or completed")
	}

	// Validate CompletedAt is set when status is completed
	if s.Status == StepStatusCompleted && s.CompletedAt == nil {
		return errors.New("completed_at must be set when step is completed")
	}

	return nil
}

// Validate checks if a FHIRDataFile has valid fields
func (f *FHIRDataFile) Validate() error {
	// Validate file name ends with .ndjson
	if !IsValidFHIRFile(f.FileName) {
		return errors.New("file_name must end with .ndjson")
	}

	// Validate file path is safe (no path traversal)
	if !IsSafePath(f.FilePath) {
		return fmt.Errorf("unsafe file_path detected: %s", f.FilePath)
	}

	// Validate file size is positive
	if f.FileSize <= 0 {
		return errors.New("file_size must be greater than 0")
	}

	// Validate line count is non-negative
	if f.LineCount < 0 {
		return errors.New("line_count cannot be negative")
	}

	// Validate source step is recognized
	if !IsValidStepName(f.SourceStep) {
		return fmt.Errorf("invalid source_step: %s", f.SourceStep)
	}

	return nil
}

const maxBundleSplitThresholdMB = 100

// Validate checks if a ProjectConfig has valid fields for a pipeline run. It
// includes the checks of ValidateCommon.
func (c *ProjectConfig) Validate() error {
	return runChecks(
		c.validateStepList,
		c.validateStepServiceURLs,
		c.validateTORCHConfig,
		c.validateSendConfig,
		c.validateServiceURLsWellFormed,
		c.validateWaitStepPlacement,
		c.validateSplitThreshold,
		c.validateCompressionLevel,
		c.Services.CRTDLPreprocessing.Validate,
		c.ValidateCommon,
	)
}

func (c *ProjectConfig) validateStepList() error {
	if len(c.Pipeline.EnabledSteps) == 0 {
		return errors.New("at least one pipeline step must be enabled")
	}

	firstStep := c.Pipeline.EnabledSteps[0]
	if firstStep != StepTorchImport && firstStep != StepLocalImport && firstStep != StepHttpImport {
		return errors.New("first enabled step must be an import step (torch, local_import, or http_import)")
	}

	for _, step := range c.Pipeline.EnabledSteps {
		if !IsValidStepName(step) {
			return fmt.Errorf("unrecognized step in enabled_steps: %s", step)
		}
	}
	return nil
}

func (c *ProjectConfig) validateWaitStepPlacement() error {
	steps := c.Pipeline.EnabledSteps
	for i := 1; i < len(steps); i++ {
		if steps[i] == StepWait && steps[i-1] == StepWait {
			return fmt.Errorf("consecutive wait steps not allowed at position %d: redundant", i)
		}
	}
	return nil
}

func (c *ProjectConfig) validateSplitThreshold() error {
	mb := c.Services.DIMP.BundleSplitThresholdMB
	if mb <= 0 {
		return fmt.Errorf("bundle_split_threshold_mb must be > 0, got %d", mb)
	}
	if mb > maxBundleSplitThresholdMB {
		return fmt.Errorf("bundle_split_threshold_mb must be <= %d, got %d", maxBundleSplitThresholdMB, mb)
	}
	return nil
}

func (c *ProjectConfig) validateCompressionLevel() error {
	switch strings.ToLower(c.Compression.Level) {
	case "fastest", "default", "better", "best", "":
		return nil
	default:
		return fmt.Errorf("invalid compression level %q: must be one of fastest, default, better, best", c.Compression.Level)
	}
}

func (c *ProjectConfig) validateStepServiceURLs() error {
	for _, step := range c.Pipeline.EnabledSteps {
		if !c.Services.HasServiceURL(step) {
			switch step {
			case StepDIMP, StepValidation, StepSend:
				return fmt.Errorf("service URL required for enabled step '%s'", step)
			}
		}
	}
	return nil
}

func (c *ProjectConfig) validateTORCHConfig() error {
	// An explicit TORCH configuration is validated even when the torch step is disabled.
	torchIsConfigured := c.Services.TORCH.BaseURL != "" || c.Services.TORCH.EffectiveAuth() != (AuthConfig{})
	if c.Pipeline.IsStepEnabled(StepTorchImport) || torchIsConfigured {
		if err := c.Services.TORCH.Validate(); err != nil {
			return fmt.Errorf("TORCH config validation failed: %w", err)
		}
	}
	return nil
}

func (c *ProjectConfig) validateSendConfig() error {
	if c.Pipeline.IsStepEnabled(StepSend) {
		if err := c.Services.Send.Validate(); err != nil {
			return fmt.Errorf("send config validation failed: %w", err)
		}
	}
	return nil
}

func (c *ProjectConfig) validateServiceURLsWellFormed() error {
	if err := c.Services.DIMP.Validate(); err != nil {
		return err
	}
	if err := c.Services.Validation.Validate(); err != nil {
		return err
	}
	if c.Services.Validation.URL != "" {
		if _, err := url.Parse(c.Services.Validation.URL); err != nil {
			return fmt.Errorf("invalid validation url: %w", err)
		}
	}
	return nil
}

// ValidateCommon checks the fields that every command uses, also commands that
// run no pipeline: the retry settings and jobs_dir.
func (c *ProjectConfig) ValidateCommon() error {
	if err := c.Retry.Validate(); err != nil {
		return err
	}
	if c.JobsDir == "" {
		return errors.New("jobs_dir is required")
	}
	return nil
}

// Validate checks the retry bounds.
func (r *RetryConfig) Validate() error {
	if r.MaxAttempts < 1 || r.MaxAttempts > 10 {
		return errors.New("max_attempts must be between 1 and 10")
	}
	if r.InitialBackoffMs <= 0 {
		return errors.New("initial_backoff_ms must be positive")
	}
	if r.MaxBackoffMs <= 0 {
		return errors.New("max_backoff_ms must be positive")
	}
	if r.InitialBackoffMs >= r.MaxBackoffMs {
		return errors.New("initial_backoff_ms must be less than max_backoff_ms")
	}
	return nil
}

// ValidateJobsDir checks if the jobs directory exists and is writable
// Creates the directory automatically if it doesn't exist
func ValidateJobsDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Create directory with appropriate permissions
			if err := os.MkdirAll(path, 0755); err != nil {
				return fmt.Errorf("failed to create jobs directory: %w", err)
			}
			// Directory created successfully, no need to check further
			return nil
		}
		return fmt.Errorf("cannot access jobs directory: %w", err)
	}

	if !info.IsDir() {
		return fmt.Errorf("jobs_dir is not a directory: %s", path)
	}

	// Check write permission by attempting to create a temp file
	testFile := fmt.Sprintf("%s/.write_test_%s", path, uuid.New().String())
	f, err := os.Create(testFile)
	if err != nil {
		return fmt.Errorf("jobs directory is not writable: %w", err)
	}
	_ = f.Close()
	_ = os.Remove(testFile)

	return nil
}

// ValidateServiceConnectivity checks if required service URLs are reachable.
// This performs a lightweight HTTP HEAD request to verify connectivity.
// If transport is non-nil it is used for custom TLS settings.
func (c *ProjectConfig) ValidateServiceConnectivity(transport *http.Transport) error {
	client := &http.Client{
		Timeout: 5 * time.Second, // Quick connectivity check
	}
	if transport != nil {
		client.Transport = transport
	}

	for _, step := range c.Pipeline.EnabledSteps {
		var serviceURL string
		var serviceName string

		switch step {
		case StepDIMP:
			serviceURL = c.Services.DIMP.URL
			serviceName = "DIMP"
		case StepValidation:
			serviceURL = c.Services.Validation.URL
			serviceName = "Validation"
		case StepSend:
			// S3 mode uses the AWS SDK for connectivity; a plain HTTP HEAD won't work
			// because S3 requests require AWS Signature V4 signing
			if c.Services.Send.SendAs == SendModeS3Upload {
				continue
			}
			serviceURL = c.Services.GetServiceURL(StepSend)
			serviceName = "Send"
		default:
			continue // Skip steps that don't require external services
		}

		if serviceURL == "" {
			continue // Already validated in Validate()
		}

		// Parse the base URL
		parsedURL, err := url.Parse(serviceURL)
		if err != nil {
			return fmt.Errorf("invalid %s service URL: %w", serviceName, err)
		}

		// Construct a simple health check URL (just the base)
		checkURL := fmt.Sprintf("%s://%s", parsedURL.Scheme, parsedURL.Host)

		// Attempt to connect
		req, err := http.NewRequest("HEAD", checkURL, nil)
		if err != nil {
			return fmt.Errorf("failed to create request for %s service: %w", serviceName, err)
		}

		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("%s service unreachable at %s: %w", serviceName, checkURL, err)
		}
		_ = resp.Body.Close()

		// Any response (even 404) means the host is reachable
		// We're just checking connectivity, not full service health
	}

	return nil
}
