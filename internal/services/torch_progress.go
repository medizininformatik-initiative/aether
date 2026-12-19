package services

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/ui"
)

// TORCHProgressExtensionURL identifies the torch-job-progress extension on the
// TORCH Task resource.
const TORCHProgressExtensionURL = "https://torch.mii.de/fhir/torch-job-progress"

// BatchStage is one stage of the TORCH batch pipeline.
type BatchStage string

const (
	StageConsentFetch     BatchStage = "CONSENT_FETCH"
	StageDirectLoad       BatchStage = "DIRECT_LOAD"
	StageReferenceResolve BatchStage = "REFERENCE_RESOLVE"
	StageCascadingDelete  BatchStage = "CASCADING_DELETE"
	StageCopyRedact       BatchStage = "COPY_REDACT"
)

// TORCHActiveBatch is one batch that TORCH processes at this moment.
type TORCHActiveBatch struct {
	BatchID string
	Stage   BatchStage
}

// TORCHProgress is the extraction progress that TORCH reports on its Task
// resource once the cohort query is done.
type TORCHProgress struct {
	CohortSize       int
	BatchSize        int
	BatchesTotal     int
	BatchesCompleted int
	ActiveBatches    []TORCHActiveBatch
}

// TORCHBatchStages is the TORCH batch pipeline in order. TORCH processes each
// batch through these stages.
var TORCHBatchStages = []BatchStage{
	StageConsentFetch,
	StageDirectLoad,
	StageReferenceResolve,
	StageCascadingDelete,
	StageCopyRedact,
}

// StageIndex returns the 1-based position of the batch's stage, or 0 for an
// unknown stage.
func (b TORCHActiveBatch) StageIndex() int {
	for i, stage := range TORCHBatchStages {
		if stage == b.Stage {
			return i + 1
		}
	}
	return 0
}

// Fraction estimates the completed part of the extraction as a value in
// [0, 1]. An active batch counts as stageIndex/5 of a batch. Stages get equal
// weight, so the value is an estimate.
func (p TORCHProgress) Fraction() float64 {
	if p.BatchesTotal <= 0 {
		return 0
	}
	done := float64(p.BatchesCompleted)
	for _, batch := range p.ActiveBatches {
		done += float64(batch.StageIndex()) / float64(len(TORCHBatchStages))
	}
	return min(done/float64(p.BatchesTotal), 1)
}

// PatientsDone returns the number of patients in completed batches, capped at
// the cohort size because the last batch can be smaller than BatchSize.
func (p TORCHProgress) PatientsDone() int {
	return min(p.BatchesCompleted*p.BatchSize, p.CohortSize)
}

// Summary returns a one-line text of the progress, for logs and the status
// command.
func (p TORCHProgress) Summary() string {
	summary := fmt.Sprintf("%d/%d batches (%d/%d patients)",
		p.BatchesCompleted, p.BatchesTotal, p.PatientsDone(), p.CohortSize)
	if len(p.ActiveBatches) == 0 {
		return summary
	}
	stages := make([]string, len(p.ActiveBatches))
	for i, batch := range p.ActiveBatches {
		stages[i] = fmt.Sprintf("%s (%d/%d)", batch.Stage, batch.StageIndex(), len(TORCHBatchStages))
	}
	return summary + ", active: " + strings.Join(stages, ", ")
}

// terminalBarWidth is the character width of the textual progress bar.
const terminalBarWidth = 16

// TerminalLine returns the progress line for the terminal: a bar, a percent
// value, and the summary.
func (p TORCHProgress) TerminalLine() string {
	fraction := p.Fraction()
	return fmt.Sprintf("TORCH extraction %s %d%% — %s",
		ui.RenderBar(fraction, terminalBarWidth), int(fraction*100), p.Summary())
}

type fhirExtension struct {
	URL          string          `json:"url"`
	ValueInteger *int            `json:"valueInteger,omitempty"`
	ValueString  string          `json:"valueString,omitempty"`
	ValueObject  json.RawMessage `json:"valueObject,omitempty"`
	Extension    []fhirExtension `json:"extension,omitempty"`
}

type torchTask struct {
	ResourceType string          `json:"resourceType"`
	Extension    []fhirExtension `json:"extension"`
}

// ProgressReporter is the seam an Extractor implements when it can report
// extraction progress while it polls.
type ProgressReporter interface {
	SetProgressHandler(func(TORCHProgress))
}

// FetchJobProgress reads the torch-job-progress extension from
// GET {BaseURL}/fhir/Task/{jobID}. It returns nil when the server does not
// supply usable progress (error, non-200, no extension). It never fails the
// extraction.
func (c *TORCHClient) FetchJobProgress(jobID string) *TORCHProgress {
	progress, _ := c.fetchJobProgressChecked(jobID)
	return progress
}

func (c *TORCHClient) taskURL(jobID string) string {
	return fmt.Sprintf("%s/fhir/Task/%s", c.config.BaseURL, jobID)
}

// CancelExtraction stops the TORCH job with the Task API operation
// POST {BaseURL}/fhir/Task/{jobID}/$cancel.
func (c *TORCHClient) CancelExtraction(ctx context.Context, jobID string) error {
	cancelURL := c.taskURL(jobID) + "/$cancel"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cancelURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create cancel request: %w", err)
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return fmt.Errorf("failed to add auth header: %w", err)
	}

	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		return fmt.Errorf("TORCH cancel request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return &TORCHError{
			Operation:  "cancel",
			StatusCode: resp.StatusCode,
			Message:    safeErrorAnswer(bodyBytes),
			ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
		}
	}
	return nil
}

// ExtractionGone tells if the status URL of a TORCH job answers 404 or 410,
// thus the TORCH job does not exist. It sends one request.
func (c *TORCHClient) ExtractionGone(ctx context.Context, statusURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return false, fmt.Errorf("failed to create status request: %w", err)
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return false, fmt.Errorf("failed to add auth header: %w", err)
	}
	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		return false, fmt.Errorf("TORCH status request failed: %w", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone, nil
}

// TORCH job status codes in Task.businessStatus that tell why TORCH rejects a
// cancel with 409.
const (
	TORCHStatusFailed  = "FAILED"
	TORCHStatusDeleted = "DELETED"
)

// ExtractionStatus returns the TORCH job status code from the businessStatus
// of GET {BaseURL}/fhir/Task/{jobID}, for example COMPLETED. It sends one
// request.
func (c *TORCHClient) ExtractionStatus(ctx context.Context, jobID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.taskURL(jobID), nil)
	if err != nil {
		return "", fmt.Errorf("failed to create task request: %w", err)
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		return "", fmt.Errorf("failed to add auth header: %w", err)
	}
	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		return "", fmt.Errorf("TORCH task request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("TORCH task request returned status %d", resp.StatusCode)
	}
	var task struct {
		BusinessStatus struct {
			Coding []struct {
				System string `json:"system"`
				Code   string `json:"code"`
			} `json:"coding"`
		} `json:"businessStatus"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&task); err != nil {
		return "", fmt.Errorf("failed to decode TORCH task: %w", err)
	}
	for _, coding := range task.BusinessStatus.Coding {
		if coding.System == torchJobStatusSystem {
			return coding.Code, nil
		}
	}
	return "", fmt.Errorf("TORCH task has no job status")
}

const torchJobStatusSystem = "https://medizininformatik-initiative.de/torch/job-status"

// fetchJobProgressChecked fetches progress and also reports whether the Task
// API is usable. `supported == false` (status 404, 405 or 501, a body that is
// not a Task, or a request that cannot be built) tells the poll loop to stop
// asking. Each other failure keeps `supported == true`, so a later poll asks
// again.
func (c *TORCHClient) fetchJobProgressChecked(jobID string) (progress *TORCHProgress, supported bool) {
	req, err := http.NewRequest("GET", c.taskURL(jobID), nil)
	if err != nil {
		c.logger.Debug("TORCH progress request creation failed", "error", err)
		return nil, false
	}
	if err := c.httpClient.ApplyAuth(req, c.config.EffectiveAuth()); err != nil {
		c.logger.Debug("TORCH progress auth failed", "error", err)
		return nil, true
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.DoOnce(req)
	if err != nil {
		c.logger.Debug("TORCH progress fetch failed", "error", err)
		return nil, true
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		c.logger.Debug("TORCH progress fetch returned non-OK status", "status_code", resp.StatusCode)
		return nil, !taskAPIMissingStatus(resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		c.logger.Debug("TORCH progress body read failed", "error", err)
		return nil, true
	}

	return parseTaskProgress(body)
}

func taskAPIMissingStatus(status int) bool {
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	}
	return false
}

// parseTaskProgress extracts TORCHProgress from a FHIR Task resource body.
// A body that is not a Task marks the Task API unsupported; a Task without
// the progress extension is supported but carries no progress yet.
func parseTaskProgress(body []byte) (*TORCHProgress, bool) {
	var task torchTask
	if err := json.Unmarshal(body, &task); err != nil {
		return nil, false
	}
	if task.ResourceType != "Task" {
		return nil, false
	}

	for _, ext := range task.Extension {
		if ext.URL == TORCHProgressExtensionURL {
			return progressFromExtension(ext), true
		}
	}
	return nil, true
}

func progressFromExtension(ext fhirExtension) *TORCHProgress {
	progress := &TORCHProgress{}
	for _, sub := range ext.Extension {
		switch sub.URL {
		case "cohortSize":
			progress.CohortSize = intValue(sub)
		case "batchSize":
			progress.BatchSize = intValue(sub)
		case "batchesTotal":
			progress.BatchesTotal = intValue(sub)
		case "batchesCompleted":
			progress.BatchesCompleted = intValue(sub)
		case "activeBatch":
			progress.ActiveBatches = append(progress.ActiveBatches, activeBatchFromExtension(sub))
		}
	}
	return progress
}

func activeBatchFromExtension(ext fhirExtension) TORCHActiveBatch {
	batch := TORCHActiveBatch{}
	for _, sub := range ext.Extension {
		switch sub.URL {
		case "batchId":
			batch.BatchID = sub.ValueString
		case "stage":
			batch.Stage = BatchStage(sub.ValueString)
		}
	}
	return batch
}

func intValue(ext fhirExtension) int {
	if ext.ValueInteger == nil {
		return 0
	}
	return *ext.ValueInteger
}
