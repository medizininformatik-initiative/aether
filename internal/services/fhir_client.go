package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// FHIRClient handles sending NDJSON files to a FHIR server
type FHIRClient struct {
	url        string
	batchSize  int
	auth       models.AuthConfig
	httpClient *HTTPClient
	logger     *lib.Logger
	dump       *RequestDump
}

// DumpFailedRequestsTo makes the client write each rejected transaction bundle
// to dump. Pass nil to disable.
func (c *FHIRClient) DumpFailedRequestsTo(dump *RequestDump) {
	c.dump = dump
}

// FHIRUploadStats contains statistics from uploading an NDJSON file
type FHIRUploadStats struct {
	ResourcesUploaded int
	BatchesSent       int
}

// FHIRError represents an error from the FHIR server
type FHIRError struct {
	StatusCode int
	Message    string
	ErrorType  models.ErrorType
}

func (e *FHIRError) Error() string {
	return fmt.Sprintf("FHIR server error: HTTP %d: %s", e.StatusCode, e.Message)
}

// IsRetryable returns true if the error is transient
func (e *FHIRError) IsRetryable() bool {
	return e.ErrorType == models.ErrorTypeTransient
}

// NewFHIRClient creates a new FHIR client from SendConfig
func NewFHIRClient(config models.SendConfig, httpClient *HTTPClient, logger *lib.Logger) *FHIRClient {
	return &FHIRClient{
		url:        config.URL,
		batchSize:  config.GetBatchSize(),
		auth:       config.Auth,
		httpClient: httpClient,
		logger:     logger,
	}
}

// NewFHIRClientWithParams creates a FHIR client with explicit parameters
func NewFHIRClientWithParams(url string, batchSize int, auth models.AuthConfig, httpClient *HTTPClient, logger *lib.Logger) *FHIRClient {
	if batchSize <= 0 {
		batchSize = 100
	}
	return &FHIRClient{
		url:        url,
		batchSize:  batchSize,
		auth:       auth,
		httpClient: httpClient,
		logger:     logger,
	}
}

// UploadNDJSON reads resources from an NDJSON reader and uploads them to the FHIR server
// using transaction bundles. Returns upload statistics.
func (c *FHIRClient) UploadNDJSON(filePath string, reader io.Reader) (*FHIRUploadStats, error) {
	stats := &FHIRUploadStats{}

	rest, err := c.sendFullBatches(filePath, reader, stats)
	if err != nil {
		return stats, err
	}

	if len(rest) > 0 {
		if err := c.flushBatch(filePath, rest, stats); err != nil {
			return stats, fmt.Errorf("failed to send final batch from %s: %w", filepath.Base(filePath), err)
		}
	}

	return stats, nil
}

// sendFullBatches reads the NDJSON stream and sends every complete batch. It
// returns the resources that remain after the last complete batch.
func (c *FHIRClient) sendFullBatches(filePath string, reader io.Reader, stats *FHIRUploadStats) ([]json.RawMessage, error) {
	batchSize := c.batchSize
	lines := &newlineIndex{r: reader}
	dec := json.NewDecoder(lines)
	var batch []json.RawMessage

	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return batch, fmt.Errorf("error reading %s: %w", filepath.Base(filePath), err)
		}

		if !isJSONObject(raw) {
			line := lines.lineAt(dec.InputOffset() - int64(len(raw)))
			return nil, fmt.Errorf("%s line %d: expected a JSON object", filepath.Base(filePath), line)
		}

		batch = append(batch, raw)

		if len(batch) >= batchSize {
			if err := c.flushBatch(filePath, batch, stats); err != nil {
				return nil, fmt.Errorf("failed to send batch from %s: %w", filepath.Base(filePath), err)
			}
			batch = nil
		}
	}

	return batch, nil
}

func isJSONObject(raw json.RawMessage) bool {
	return len(raw) > 0 && raw[0] == '{'
}

// newlineIndex records the offset of each newline that passes through it, so
// that a byte offset maps to a line number.
type newlineIndex struct {
	r        io.Reader
	offset   int64
	newlines []int64
}

func (n *newlineIndex) Read(p []byte) (int, error) {
	count, err := n.r.Read(p)
	for i := 0; i < count; i++ {
		if p[i] == '\n' {
			n.newlines = append(n.newlines, n.offset+int64(i))
		}
	}
	n.offset += int64(count)
	return count, err
}

// lineAt returns the 1-based line number of the byte at offset.
func (n *newlineIndex) lineAt(offset int64) int {
	return sort.Search(len(n.newlines), func(i int) bool { return n.newlines[i] >= offset }) + 1
}

// flushBatch sends one batch and counts it in stats.
func (c *FHIRClient) flushBatch(filePath string, batch []json.RawMessage, stats *FHIRUploadStats) error {
	if err := c.sendBatch(batch, batchLabel(filePath, stats.BatchesSent+1)); err != nil {
		return err
	}
	stats.ResourcesUploaded += len(batch)
	stats.BatchesSent++
	return nil
}

// batchLabel names one batch of a file for a dump of a failed request.
func batchLabel(filePath string, batchNumber int) string {
	base := lib.GetUncompressedFilename(filepath.Base(filePath))
	return fmt.Sprintf("%s-batch-%d", strings.TrimSuffix(base, filepath.Ext(base)), batchNumber)
}

// sendBatch creates a transaction bundle and POSTs it to the FHIR server.
// label identifies the batch in a dump of a failed request.
func (c *FHIRClient) sendBatch(resources []json.RawMessage, label string) error {
	bundle := c.createTransactionBundle(resources)

	// Skip sending if no entries (e.g., empty bundles were unwrapped)
	if bundle == nil {
		return nil
	}

	req, jsonData, err := c.newBundleRequest(bundle)
	if err != nil {
		return err
	}

	c.logger.Debug("Sending FHIR transaction bundle",
		"url", req.URL.String(),
		"resource_count", len(resources),
		"bundle_size_bytes", len(jsonData))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return c.rejectedBundleError(resp, jsonData, label)
	}

	c.logger.Debug("FHIR transaction bundle sent successfully",
		"status", resp.StatusCode,
		"resource_count", len(resources))

	return nil
}

// newBundleRequest marshals the bundle and builds the authenticated POST
// request for it. It also returns the marshaled bundle for a dump.
func (c *FHIRClient) newBundleRequest(bundle map[string]any) (*http.Request, []byte, error) {
	jsonData, err := json.Marshal(bundle)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal bundle: %w", err)
	}

	url := strings.TrimSuffix(c.url, "/") + "/fhir"

	req, err := http.NewRequest("POST", url, bytes.NewReader(jsonData))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/fhir+json")
	req.Header.Set("Accept", "application/fhir+json")

	if err := c.addAuthHeader(req); err != nil {
		return nil, nil, fmt.Errorf("failed to add auth header: %w", err)
	}

	return req, jsonData, nil
}

// rejectedBundleError dumps the rejected bundle, if a dump is set, and gives
// the error for the server answer.
func (c *FHIRClient) rejectedBundleError(resp *http.Response, jsonData []byte, label string) error {
	body, _ := io.ReadAll(resp.Body)
	c.dump.Write(label, jsonData, resp.StatusCode, body)
	return &FHIRError{
		StatusCode: resp.StatusCode,
		Message:    string(body),
		ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
	}
}

// addAuthHeader adds the appropriate Authorization header based on auth config,
// delegating to the shared auth mechanism owned by HTTPClient.
func (c *FHIRClient) addAuthHeader(req *http.Request) error {
	return c.httpClient.ApplyAuth(req, c.auth)
}

// createTransactionBundle creates a FHIR transaction Bundle from raw resources.
// It unwraps collection/searchset/transaction Bundles, extracting their entries as individual resources.
// Each resource keeps its original bytes, so the written precision of numbers does not change.
// Returns nil if there are no entries to include (e.g., empty bundles were unwrapped).
func (c *FHIRClient) createTransactionBundle(resources []json.RawMessage) map[string]any {
	entries := make([]map[string]any, 0)

	for _, resourceRaw := range resources {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(resourceRaw, &fields); err != nil {
			entries = append(entries, map[string]any{
				"resource": resourceRaw,
				"request": map[string]any{
					"method": "POST",
					"url":    "Resource",
				},
			})
			continue
		}

		// Transaction bundles from TORCH are unwrapped because we create our own transaction.
		if stringField(fields, "resourceType") == "Bundle" {
			switch stringField(fields, "type") {
			case "collection", "searchset", "transaction":
				for _, entryResource := range bundleEntryResources(fields) {
					entries = append(entries, c.createEntryFromResource(entryResource))
				}
				continue
			}
		}

		entries = append(entries, c.createEntryFromResource(resourceRaw))
	}

	if len(entries) == 0 {
		return nil
	}

	return map[string]any{
		"resourceType": "Bundle",
		"type":         "transaction",
		"entry":        entries,
	}
}

// stringField returns the value of a string field, or "" if the field is absent or not a string.
func stringField(fields map[string]json.RawMessage, name string) string {
	var value string
	if raw, ok := fields[name]; ok {
		_ = json.Unmarshal(raw, &value)
	}
	return value
}

// bundleEntryResources returns the raw resource of each Bundle entry that holds a resource object.
func bundleEntryResources(bundle map[string]json.RawMessage) []json.RawMessage {
	var entries []json.RawMessage
	if err := json.Unmarshal(bundle["entry"], &entries); err != nil {
		return nil
	}

	resources := make([]json.RawMessage, 0, len(entries))
	for _, entryRaw := range entries {
		var entry struct {
			Resource json.RawMessage `json:"resource"`
		}
		if err := json.Unmarshal(entryRaw, &entry); err != nil {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry.Resource, &fields); err != nil || fields == nil {
			continue
		}
		resources = append(resources, entry.Resource)
	}
	return resources
}

// createEntryFromResource creates a transaction Bundle entry from a raw resource.
func (c *FHIRClient) createEntryFromResource(resourceRaw json.RawMessage) map[string]any {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(resourceRaw, &fields)
	resourceType := stringField(fields, "resourceType")
	id := stringField(fields, "id")

	var request map[string]any
	if id != "" {
		request = map[string]any{
			"method": "PUT",
			"url":    fmt.Sprintf("%s/%s", resourceType, id),
		}
	} else {
		request = map[string]any{
			"method": "POST",
			"url":    resourceType,
		}
	}

	return map[string]any{
		"resource": resourceRaw,
		"request":  request,
	}
}
