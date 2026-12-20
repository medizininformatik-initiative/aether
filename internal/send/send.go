// Package send uploads files to the configured destination. It does not know
// about pipeline jobs, so callers with and without a job can use it.
package send

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// File is one file to send.
type File struct {
	// Path is the location of the file on disk.
	Path string
	// Name is the path relative to the input root. s3_upload requires it, and
	// uses it as the suffix of the S3 key and as the name in the manifest.
	Name string
	// EntryName is the name of the file in its transfer_load zip archive. When
	// EntryName is empty, the name is the base name of Path.
	EntryName string
	// SHA256 is the hex SHA-256 of the file, if the caller knows it. An
	// s3_upload resume then compares it with the manifest and does not read
	// the file for this purpose.
	SHA256 string
}

// State holds the paths where a send writes its own files.
type State struct {
	// ManifestPath is the send manifest file of an s3_upload send.
	ManifestPath string
	// TransferManifestPath is the send manifest file of a transfer_load send.
	TransferManifestPath string
	// FailedRequestsDir receives the dumps of rejected requests when
	// Config.DumpFailedRequests is set.
	FailedRequestsDir string
}

// Request describes one send.
type Request struct {
	// JobID is the S3 key prefix and the manifest ID. It must not be empty.
	JobID  string
	Config models.SendConfig
	Retry  models.RetryConfig
	TLS    models.TLSConfig
	Files  []File
	State  State
}

func (r Request) validate() error {
	if len(r.Files) == 0 {
		return errors.New("no files to send")
	}
	if r.JobID == "" {
		return errors.New("job ID is empty")
	}
	return r.validateState()
}

// validateState checks that the state paths and the file names that the send
// mode needs are set.
func (r Request) validateState() error {
	if r.Config.SendAs == models.SendModeS3Upload {
		if r.State.ManifestPath == "" {
			return errors.New("manifest path is empty")
		}
		for _, file := range r.Files {
			if file.Name == "" {
				return fmt.Errorf("file %s has no name", file.Path)
			}
		}
	}
	if r.Config.DumpFailedRequests && r.State.FailedRequestsDir == "" {
		return errors.New("failed requests directory is empty")
	}
	if r.Config.SendAs == models.SendModeTransferLoad && r.State.TransferManifestPath == "" {
		return errors.New("transfer manifest path is empty")
	}
	return nil
}

// Result reports what a send did.
type Result struct {
	FilesProcessed int
}

// Send sends the files of the request, dispatching on Config.SendAs:
//   - direct_resource_load: NDJSON files to a FHIR server via transaction bundles
//   - transfer_load: to a transfer FHIR server via Binary/DocumentReference
//   - s3_upload: to an S3 bucket
//
// The context limits only the S3 upload.
func Send(ctx context.Context, req Request, logger *lib.Logger) (Result, error) {
	if err := req.Config.Validate(); err != nil {
		return Result{}, err
	}
	if err := req.validate(); err != nil {
		return Result{}, err
	}

	switch req.Config.SendAs {
	case models.SendModeDirectResourceLoad:
		return sendDirectResourceLoad(req, logger)
	case models.SendModeTransferLoad:
		return sendTransferLoad(req, logger)
	case models.SendModeS3Upload:
		return sendS3Upload(ctx, req, logger)
	default:
		return Result{}, fmt.Errorf("unknown send mode: %s", req.Config.SendAs)
	}
}

// defaultS3UploaderFactory is the factory that production code uses.
// ResetS3UploaderFactory restores it.
var defaultS3UploaderFactory = func(s3Config models.S3Config, auth models.AuthConfig, tlsConfig models.TLSConfig, logger *lib.Logger) (services.S3Uploader, error) {
	return services.NewAWSS3Uploader(s3Config, auth, tlsConfig, logger)
}

// s3UploaderFactory creates an S3Uploader. Overridable in tests.
var s3UploaderFactory = defaultS3UploaderFactory

// SetS3UploaderFactoryForTesting replaces the S3 uploader factory for tests.
func SetS3UploaderFactoryForTesting(factory func(models.S3Config, models.AuthConfig, models.TLSConfig, *lib.Logger) (services.S3Uploader, error)) {
	s3UploaderFactory = factory
}

// ResetS3UploaderFactory restores the default S3 uploader factory.
func ResetS3UploaderFactory() {
	s3UploaderFactory = defaultS3UploaderFactory
}

// ClearOAuth2TokenCacheForTesting clears the OAuth2 token cache. Tests use it
// to start without cached tokens.
func ClearOAuth2TokenCacheForTesting() {
	services.ClearOAuth2TokenCache()
}

// putWithAuth performs an authenticated HTTP PUT request based on the SendConfig authentication settings.
func putWithAuth(targetURL, contentType string, body []byte, config models.SendConfig, httpClient *services.HTTPClient) (*http.Response, error) {
	req, err := http.NewRequest("PUT", targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)

	if err := httpClient.ApplyAuth(req, config.Auth); err != nil {
		return nil, fmt.Errorf("failed to add auth header: %w", err)
	}

	return httpClient.Do(req)
}

// transferNamespace is the UUID namespace of the ids of a transfer_load send.
var transferNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://github.com/medizininformatik-initiative/aether/transfer_load"))

// manifestKey is the name of a file in the send manifest. A transfer_load send
// also derives the Binary id from it.
func manifestKey(file File) string {
	if file.Name != "" {
		return file.Name
	}
	return file.Path
}

// binaryID derives the Binary id from the job and the file. Every send of the
// job gives the same id, so a repeated PUT overwrites the Binary.
func binaryID(jobID string, file File) string {
	return uuid.NewSHA1(transferNamespace, []byte("Binary/"+jobID+"/"+manifestKey(file))).String()
}

// documentReferenceID derives the DocumentReference id from the job.
func documentReferenceID(jobID string) string {
	return uuid.NewSHA1(transferNamespace, []byte("DocumentReference/"+jobID)).String()
}

// sendTransferLoad sends files to a transfer FHIR server.
// For each file: zips it, base64-encodes it, wraps it in a FHIR Binary resource
// and uploads it. Then it uploads a DocumentReference that links all Binaries.
// The ids derive from the job ID and the file name. The send manifest lists
// the uploaded files, so a repeated send of the job skips them.
func sendTransferLoad(req Request, logger *lib.Logger) (Result, error) {
	files := req.Files
	manifestPath := req.State.TransferManifestPath

	fmt.Printf("Preparing %d file(s) for transfer...\n\n", len(files))

	sendConfig := req.Config
	target := models.SendTarget{URL: sendConfig.URL, ProjectIdentifier: sendConfig.Transfer.ProjectIdentifier}
	manifest := loadOrCreateManifest(manifestPath, req.JobID, target, false, logger)

	logger.Debug("Uploading resources individually",
		"binary_count", len(files),
		"job_id", req.JobID)

	httpClient := newSendHTTPClient(req.Retry, req.TLS, logger)
	dump := newRequestDump(req, logger)

	onServer, err := checkTransferFiles(files, manifest)
	if err != nil {
		return Result{}, err
	}

	binaryIDs := binaryIDsFor(req.JobID, files)
	confirmOnServer(onServer, binaryIDs, sendConfig, httpClient, logger)

	skipped := countTrue(onServer)
	toUpload := len(files) - skipped
	uploaded := 0

	for i, file := range files {
		fileName := displayName(file)

		if onServer[i] {
			fmt.Printf("  ✓ %s already on the server\n", fileName)
			logger.Debug("Skipping Binary already on the server",
				"file", fileName,
				"id", binaryIDs[i],
				"job_id", req.JobID)
			continue
		}

		binary, err := prepareTransferBinary(file, binaryIDs[i], req.JobID, logger)
		if err != nil {
			return Result{}, err
		}

		uploaded++
		fmt.Printf("  Uploading Binary %d/%d...\n", uploaded, toUpload)
		if err := uploadBinary(binary, sendConfig, httpClient, logger, dump); err != nil {
			return Result{}, fmt.Errorf("failed to upload Binary %s: %w", binary.id, err)
		}

		manifest.Record(manifestKey(file), binary.sha256)
		saveManifestOrWarn(manifest, manifestPath, logger)
	}

	docRef := buildDocumentReference(documentReferenceID(req.JobID), binaryIDs, sendConfig.Transfer)

	fmt.Println("  Uploading DocumentReference...")
	if err := uploadDocumentReference(docRef, sendConfig, httpClient, logger, dump); err != nil {
		return Result{}, fmt.Errorf("failed to upload DocumentReference: %w", err)
	}

	manifest.MarkCompleted()
	saveManifestOrWarn(manifest, manifestPath, logger)

	fmt.Printf("\n✓ Transfer complete (%s)\n", transferSummary(uploaded, skipped))

	logger.Debug("Transfer load send step completed",
		"files_sent", uploaded,
		"files_skipped", skipped,
		"job_id", req.JobID)

	return Result{FilesProcessed: len(files)}, nil
}

// binaryIDsFor returns the Binary id of each file, in the order of files.
func binaryIDsFor(jobID string, files []File) []string {
	ids := make([]string, len(files))
	for i, file := range files {
		ids[i] = binaryID(jobID, file)
	}
	return ids
}

// countTrue counts the true values in flags.
func countTrue(flags []bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

// prepareTransferBinary reads one file and wraps it in a Binary with the id.
func prepareTransferBinary(file File, id, jobID string, logger *lib.Logger) (binaryEntry, error) {
	fileName := displayName(file)
	binary, err := createBinaryFromFile(file, id)
	if err != nil {
		return binaryEntry{}, fmt.Errorf("failed to process %s: %w", fileName, err)
	}
	fmt.Printf("  ✓ %s (%s)\n", fileName, binary.contentType)
	logger.Debug("Created Binary resource",
		"file", fileName,
		"content_type", binary.contentType,
		"job_id", jobID)
	return binary, nil
}

// transferSummary tells how many files a send uploaded and how many it
// skipped because they were already on the server.
func transferSummary(sent, skipped int) string {
	summary := fileCount(sent) + " sent"
	if skipped > 0 {
		summary += fmt.Sprintf(", %d already on the server", skipped)
	}
	return summary
}

// checkTransferFiles opens each file before the first upload, so that a
// file that cannot be read stops the send before Binaries without a
// DocumentReference are on the server. It returns, for each file, whether its
// Binary is on the server with the current content. Only a file with a record
// in the manifest is read in full, to compare its hash.
func checkTransferFiles(files []File, manifest *models.SendManifest) ([]bool, error) {
	onServer := make([]bool, len(files))
	for i, file := range files {
		key := manifestKey(file)
		var err error
		if manifest.HasRecord(key) {
			var hash string
			hash, err = contentSHA256(file.Path)
			onServer[i] = err == nil && manifest.HasRecordWithHash(key, hash)
		} else {
			err = checkReadable(file.Path)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to process %s: %w", displayName(file), err)
		}
	}
	return onServer, nil
}

// binarySearchChunk is the maximum number of ids in one Binary search, so that
// the URL stays short.
const binarySearchChunk = 50

// maxSearchResponseBytes is the maximum size of a Binary search response. A
// server that ignores _summary can send the full data of every Binary.
const maxSearchResponseBytes = 1 << 20

// confirmOnServer asks the server which Binaries that the manifest records
// still exist, and clears onServer for each one that does not. The manifest
// knows only what the server accepted, and the server can delete a Binary
// that no DocumentReference points to before the send resumes. If the search
// fails, every file is uploaded again: the PUTs keep the ids, so this is safe.
func confirmOnServer(onServer []bool, ids []string, config models.SendConfig, httpClient *services.HTTPClient, logger *lib.Logger) {
	recorded := selectIDs(onServer, ids)
	found := make(map[string]bool, len(recorded))
	for chunk := range slices.Chunk(recorded, binarySearchChunk) {
		if err := searchBinaries(chunk, found, config, httpClient); err != nil {
			logger.Warn("Cannot check the Binaries on the server, uploading all files again", "error", err)
			clear(onServer)
			return
		}
	}
	for i, ok := range onServer {
		if ok && !found[ids[i]] {
			onServer[i] = false
			logger.Warn("Binary in the send manifest is not on the server, uploading it again", "id", ids[i])
		}
	}
}

// selectIDs returns the ids whose flag is true.
func selectIDs(flags []bool, ids []string) []string {
	var selected []string
	for i, ok := range flags {
		if ok {
			selected = append(selected, ids[i])
		}
	}
	return selected
}

// searchBinaries adds to found the ids of the Binaries that exist on the
// server. _summary=true leaves out Binary.data, so the response stays small.
func searchBinaries(ids []string, found map[string]bool, config models.SendConfig, httpClient *services.HTTPClient) error {
	req, err := newBinarySearchRequest(ids, config, httpClient)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("search returned status %d", resp.StatusCode)
	}
	return collectBinaryIDs(resp.Body, found)
}

// newBinarySearchRequest builds the GET request that searches Binaries by id.
func newBinarySearchRequest(ids []string, config models.SendConfig, httpClient *services.HTTPClient) (*http.Request, error) {
	query := url.Values{}
	query.Set("_id", strings.Join(ids, ","))
	query.Set("_summary", "true")
	query.Set("_count", strconv.Itoa(len(ids)))
	targetURL := fmt.Sprintf("%s/fhir/Binary?%s", strings.TrimSuffix(config.URL, "/"), query.Encode())

	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Accept", "application/fhir+json")
	if err := httpClient.ApplyAuth(req, config.Auth); err != nil {
		return nil, fmt.Errorf("failed to add auth header: %w", err)
	}
	return req, nil
}

// collectBinaryIDs reads a search Bundle from r and adds the id of each entry
// to found.
func collectBinaryIDs(r io.Reader, found map[string]bool) error {
	var bundle struct {
		Entry []struct {
			Resource struct {
				ID string `json:"id"`
			} `json:"resource"`
		} `json:"entry"`
	}
	body, err := io.ReadAll(io.LimitReader(r, maxSearchResponseBytes+1))
	if err != nil {
		return fmt.Errorf("failed to read search result: %w", err)
	}
	if len(body) > maxSearchResponseBytes {
		return fmt.Errorf("search result is larger than %d bytes", maxSearchResponseBytes)
	}
	if err := json.Unmarshal(body, &bundle); err != nil {
		return fmt.Errorf("failed to decode search result: %w", err)
	}
	for _, e := range bundle.Entry {
		found[e.Resource.ID] = true
	}
	return nil
}

// loadOrCreateManifest loads the send manifest, or starts a new one when
// loading fails, no manifest exists, or it is for another job or target. With
// restartWhenComplete, a complete manifest also starts a new one. An S3 send
// needs this, because aether does not check that an object is still in the
// bucket, and a consumer can remove the objects after a complete send.
func loadOrCreateManifest(path, jobID string, target models.SendTarget, restartWhenComplete bool, logger *lib.Logger) *models.SendManifest {
	manifest, err := models.LoadSendManifest(path)
	switch {
	case errors.Is(err, models.ErrOldSendManifestFormat):
		logger.Warn("Send manifest has an old format, uploading all files again", "path", path)
	case err != nil:
		logger.Warn("Failed to load send manifest, starting fresh", "error", err)
	}
	switch {
	case manifest == nil, restartWhenComplete && manifest.CompletedAt != nil:
		return models.NewSendManifest(jobID, target)
	case !manifest.IsFor(jobID, target):
		logger.Warn("Send manifest is for another job or target, starting fresh",
			"manifest_job_id", manifest.JobID, "manifest_url", manifest.Target.URL,
			"manifest_bucket", manifest.Target.Bucket)
		return models.NewSendManifest(jobID, target)
	}
	return manifest
}

// saveManifestOrWarn saves the manifest and only warns on failure. The
// manifest only avoids repeated uploads, so a lost manifest costs only a
// repeated upload.
func saveManifestOrWarn(manifest *models.SendManifest, path string, logger *lib.Logger) {
	if err := models.SaveSendManifest(manifest, path); err != nil {
		logger.Warn("Failed to save send manifest", "error", err)
	}
}

// newSendHTTPClient returns the client for the uploads of the transfer and the
// FHIR send modes.
func newSendHTTPClient(retry models.RetryConfig, tls models.TLSConfig, logger *lib.Logger) *services.HTTPClient {
	return services.NewHTTPClient(30*time.Second, retry, tls, logger)
}

// sendDirectResourceLoad uploads NDJSON files to a FHIR server using transaction bundles.
// Core files (core.ndjson) are loaded first before other NDJSON files to ensure
// base resources are created before dependent resources.
func sendDirectResourceLoad(req Request, logger *lib.Logger) (Result, error) {
	paths := make([]string, len(req.Files))
	for i, file := range req.Files {
		paths[i] = file.Path
	}

	coreFiles, otherFiles := partitionCoreFiles(paths)
	orderedFiles := append(coreFiles, otherFiles...)

	logger.Debug("FHIR send file ordering",
		"core_files", len(coreFiles),
		"other_files", len(otherFiles),
		"total_files", len(orderedFiles))

	fhirClient := services.NewFHIRClient(req.Config, newSendHTTPClient(req.Retry, req.TLS, logger), logger)
	fhirClient.DumpFailedRequestsTo(newRequestDump(req, logger))

	fhirURL := req.Config.URL
	fmt.Printf("Uploading %d NDJSON file(s) to FHIR server: %s\n\n", len(orderedFiles), fhirURL)

	if len(coreFiles) > 0 {
		fmt.Printf("Processing core files first (%d file(s)):\n", len(coreFiles))
	}

	filesProcessed, totalResources, err := uploadNDJSONFiles(fhirClient, orderedFiles, len(coreFiles), logger)
	if err != nil {
		return Result{}, err
	}

	logger.Debug("Direct resource load send step completed",
		"files_processed", filesProcessed,
		"resources_uploaded", totalResources,
		"fhir_url", fhirURL,
		"job_id", req.JobID)

	fmt.Printf("\n✓ Uploaded %d resources from %d files to FHIR server\n", totalResources, filesProcessed)

	return Result{FilesProcessed: filesProcessed}, nil
}

// uploadNDJSONFiles uploads each file in order and returns the number of files
// and of resources that went to the server.
func uploadNDJSONFiles(fhirClient *services.FHIRClient, orderedFiles []string, coreCount int, logger *lib.Logger) (filesProcessed, totalResources int, err error) {
	for i, filePath := range orderedFiles {
		if i == coreCount && coreCount > 0 {
			fmt.Printf("\nProcessing other files (%d file(s)):\n", len(orderedFiles)-coreCount)
		}

		stats, err := uploadNDJSONFile(fhirClient, filePath, logger)
		if err != nil {
			return filesProcessed, totalResources, err
		}

		filesProcessed++
		totalResources += stats.ResourcesUploaded

		fmt.Printf("  ✓ %s (%d resources, %d batches)\n",
			filepath.Base(filePath), stats.ResourcesUploaded, stats.BatchesSent)
	}

	return filesProcessed, totalResources, nil
}

// uploadNDJSONFile opens one file, compressed or not, and uploads it.
func uploadNDJSONFile(fhirClient *services.FHIRClient, filePath string, logger *lib.Logger) (*services.FHIRUploadStats, error) {
	reader, err := lib.OpenFileForReading(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", filepath.Base(filePath), err)
	}

	stats, err := fhirClient.UploadNDJSON(filePath, reader)
	if closeErr := reader.Close(); closeErr != nil {
		logger.Warn("Failed to close file reader", "error", closeErr)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to upload %s: %w", filepath.Base(filePath), err)
	}

	return stats, nil
}

// partitionCoreFiles separates core.ndjson files from other NDJSON files
// Core files must be loaded first to establish base resources
func partitionCoreFiles(files []string) (coreFiles, otherFiles []string) {
	for _, file := range files {
		if lib.IsCoreFile(file) {
			coreFiles = append(coreFiles, file)
		} else {
			otherFiles = append(otherFiles, file)
		}
	}
	return coreFiles, otherFiles
}

// binaryContentType is the content type of every Binary. Each file is zipped
// for transfer, and application/zip is the IANA-registered type for zip archives.
const binaryContentType = "application/zip"

// binaryEntry holds a FHIR Binary resource and its metadata
type binaryEntry struct {
	id          string
	contentType string
	resource    map[string]any
	sourcePath  string
	// sha256 is the hex SHA-256 of the zipped content.
	sha256 string
}

// newRequestDump returns a dump for the send, or nil when the
// configuration leaves it off.
func newRequestDump(req Request, logger *lib.Logger) *services.RequestDump {
	if !req.Config.DumpFailedRequests {
		return nil
	}
	return services.NewRequestDump(req.State.FailedRequestsDir, logger)
}

// createBinaryFromFile reads a file, zips it, base64-encodes the content,
// and returns a FHIR Binary resource.
func createBinaryFromFile(file File, id string) (binaryEntry, error) {
	filePath := file.Path

	data, hash, err := zipSingleFile(file)
	if err != nil {
		return binaryEntry{}, fmt.Errorf("failed to zip %s: %w", filepath.Base(filePath), err)
	}

	b64 := base64.StdEncoding.EncodeToString(data)

	resource := map[string]any{
		"resourceType": "Binary",
		"id":           id,
		"contentType":  binaryContentType,
		"data":         b64,
	}

	return binaryEntry{
		id:          id,
		contentType: binaryContentType,
		resource:    resource,
		sourcePath:  filePath,
		sha256:      hash,
	}, nil
}

// dumpResource returns a copy of the Binary without its base64 payload. The
// payload only duplicates the input file, which stays on disk anyway.
func (b binaryEntry) dumpResource() map[string]any {
	stripped := make(map[string]any, len(b.resource))
	for key, value := range b.resource {
		if key == "data" {
			continue
		}
		stripped[key] = value
	}
	return stripped
}

// zipSingleFile compresses a single file into an in-memory zip archive and
// returns the hex SHA-256 of the zipped content. Uses lib.OpenFileForReading to
// transparently decompress .zst files before zipping, so the zip contains the
// raw (uncompressed) data.
func zipSingleFile(file File) ([]byte, string, error) {
	reader, err := lib.OpenFileForReading(file.Path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = reader.Close() }()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	w, err := zw.Create(zipEntryName(file))
	if err != nil {
		return nil, "", err
	}

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), reader); err != nil {
		return nil, "", err
	}

	if err := zw.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), hex.EncodeToString(h.Sum(nil)), nil
}

// contentSHA256 returns the hex SHA-256 of the content that zipSingleFile
// zips, without holding the content in memory.
func contentSHA256(path string) (string, error) {
	reader, err := lib.OpenFileForReading(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = reader.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkReadable opens the file and closes it again.
func checkReadable(path string) error {
	reader, err := lib.OpenFileForReading(path)
	if err != nil {
		return err
	}
	return reader.Close()
}

// zipEntryName gives the entry name of a file in its zip archive.
func zipEntryName(file File) string {
	return lib.GetUncompressedFilename(displayName(file))
}

// displayName gives the name of a file in messages and logs.
func displayName(file File) string {
	if file.EntryName != "" {
		return file.EntryName
	}
	return filepath.Base(file.Path)
}

// buildDocumentReference creates a FHIR DocumentReference linking all Binary resources.
func buildDocumentReference(docRefID string, binaryIDs []string, config models.TransferConfig) map[string]any {
	content := make([]map[string]any, len(binaryIDs))
	for i, id := range binaryIDs {
		content[i] = map[string]any{
			"attachment": map[string]any{
				"contentType": binaryContentType,
				"url":         fmt.Sprintf("Binary/%s", id),
			},
		}
	}

	return map[string]any{
		"resourceType": "DocumentReference",
		"id":           docRefID,
		"masterIdentifier": map[string]any{
			"system": "http://medizininformatik-initiative.de/sid/project-identifier",
			"value":  config.ProjectIdentifier,
		},
		"status":    "current",
		"docStatus": "final",
		"author": []map[string]any{
			{
				"type": "Organization",
				"identifier": map[string]any{
					"system": "http://dsf.dev/sid/organization-identifier",
					"value":  config.OrganizationIdentifier,
				},
			},
		},
		"date":    time.Now().Format(time.RFC3339),
		"content": content,
	}
}

// uploadBinary PUTs a single Binary resource to the FHIR server.
func uploadBinary(binary binaryEntry, config models.SendConfig, httpClient *services.HTTPClient, logger *lib.Logger, dump *services.RequestDump) error {
	targetURL := fmt.Sprintf("%s/fhir/Binary/%s", strings.TrimSuffix(config.URL, "/"), binary.id)
	jsonData, err := json.Marshal(binary.resource)
	if err != nil {
		return fmt.Errorf("failed to marshal Binary: %w", err)
	}

	logger.Debug("Uploading Binary resource",
		"url", targetURL,
		"id", binary.id,
		"size_bytes", len(jsonData))

	resp, err := putWithAuth(targetURL, "application/fhir+json", jsonData, config, httpClient)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		// The source file, not the base64 payload, is what an analyst needs.
		if stripped, marshalErr := json.Marshal(binary.dumpResource()); marshalErr == nil {
			dump.Write("binary-"+binary.id, stripped, resp.StatusCode,
				append(body, []byte("\n\nsource file: "+binary.sourcePath)...))
		}
		return &SendError{
			StatusCode: resp.StatusCode,
			Message:    string(body),
			ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
		}
	}

	logger.Debug("Binary resource uploaded successfully", "id", binary.id, "status", resp.StatusCode)
	return nil
}

// uploadDocumentReference PUTs the DocumentReference to the FHIR server.
func uploadDocumentReference(docRef map[string]any, config models.SendConfig, httpClient *services.HTTPClient, logger *lib.Logger, dump *services.RequestDump) error {
	id, _ := docRef["id"].(string)
	targetURL := fmt.Sprintf("%s/fhir/DocumentReference/%s", strings.TrimSuffix(config.URL, "/"), id)
	jsonData, err := json.Marshal(docRef)
	if err != nil {
		return fmt.Errorf("failed to marshal DocumentReference: %w", err)
	}

	logger.Debug("Uploading DocumentReference",
		"url", targetURL,
		"id", id,
		"size_bytes", len(jsonData))

	resp, err := putWithAuth(targetURL, "application/fhir+json", jsonData, config, httpClient)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		dump.Write("documentreference-"+id, jsonData, resp.StatusCode, body)
		return &SendError{
			StatusCode: resp.StatusCode,
			Message:    string(body),
			ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
		}
	}

	logger.Debug("DocumentReference uploaded successfully", "id", id, "status", resp.StatusCode)
	return nil
}

// sendS3Upload uploads files to an S3 bucket.
// The send manifest records each upload that the bucket accepted, with the
// SHA-256 of the file, so a repeated send of the job skips the files that have
// not changed.
func sendS3Upload(parent context.Context, req Request, logger *lib.Logger) (Result, error) {
	startTime := time.Now()

	files := req.Files
	s3Config := req.Config.S3
	manifestPath := req.State.ManifestPath

	uploader, err := s3UploaderFactory(s3Config, req.Config.Auth, req.TLS, logger)
	if err != nil {
		return Result{}, fmt.Errorf("failed to create S3 uploader: %w", err)
	}

	// The uploader reports the endpoint that the client really uses. The
	// configured endpoint can be empty while the AWS environment sets one.
	target := models.SendTarget{URL: uploader.GetEndpoint(), Bucket: uploader.GetBucket(), Region: s3Config.Region}
	manifest := loadOrCreateManifest(manifestPath, req.JobID, target, true, logger)

	fmt.Printf("Uploading %d file(s) to S3 bucket: %s\n\n", len(files), uploader.GetBucket())

	filesUploaded, filesSkipped := 0, 0
	var totalBytes int64

	for _, file := range files {
		if err := parent.Err(); err != nil {
			return Result{}, err
		}
		filePath := file.Path
		key := manifestKey(file)

		unchanged, err := matchesRecord(parent, manifest, key, file)
		if err != nil {
			return Result{}, fmt.Errorf("failed to read %s: %w", filepath.Base(filePath), err)
		}
		if unchanged {
			logger.Debug("Skipping already-uploaded file", "path", filePath)
			filesSkipped++
			continue
		}

		s3Key := req.JobID + "/" + key
		upload, err := uploadWithTimeout(parent, s3Config.Timeout, uploader, filePath, s3Key)
		if err != nil {
			return Result{}, fmt.Errorf("failed to upload %s to S3: %w", filepath.Base(filePath), err)
		}
		filesUploaded++
		totalBytes += upload.Size

		// The record holds the hash of the bytes that the upload sent, so it
		// matches the object in the bucket also if the file changed meanwhile.
		manifest.Record(key, upload.SHA256)
		saveManifestOrWarn(manifest, manifestPath, logger)

		fmt.Printf("  ✓ %s → s3://%s/%s (%s)\n",
			filepath.Base(filePath), uploader.GetBucket(), s3Key, formatSize(upload.Size))
	}

	manifest.MarkCompleted()
	saveManifestOrWarn(manifest, manifestPath, logger)

	duration := time.Since(startTime)
	fmt.Printf("\n✓ %s\n", s3Summary(filesUploaded, filesSkipped, totalBytes, uploader.GetBucket(), duration.Truncate(time.Second)))

	logger.Debug("S3 upload send step completed",
		"files_uploaded", filesUploaded,
		"files_skipped", filesSkipped,
		"total_bytes", totalBytes,
		"bucket", uploader.GetBucket(),
		"duration", duration,
		"job_id", req.JobID)

	return Result{FilesProcessed: filesUploaded + filesSkipped}, nil
}

// s3Summary tells how many files a send uploaded, with their size, and how
// many it skipped because they were unchanged.
func s3Summary(uploaded, skipped int, uploadedBytes int64, bucket string, duration time.Duration) string {
	summary := fmt.Sprintf("Uploaded %s (%s) to s3://%s in %s", fileCount(uploaded), formatSize(uploadedBytes), bucket, duration)
	if skipped > 0 {
		summary += fmt.Sprintf(", %d unchanged %s skipped", skipped, fileNoun(skipped))
	}
	return summary
}

// fileCount counts files as "1 file" or "N files".
func fileCount(n int) string {
	return fmt.Sprintf("%d %s", n, fileNoun(n))
}

// fileNoun gives "file" for one file and "files" otherwise.
func fileNoun(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}

// matchesRecord tells whether the manifest has a record for the file with the
// hash of its current content. It reads the file only if a record exists and
// the file has no known hash.
func matchesRecord(ctx context.Context, manifest *models.SendManifest, key string, file File) (bool, error) {
	if !manifest.HasRecord(key) {
		return false, nil
	}
	hash := file.SHA256
	if hash == "" {
		var err error
		if _, hash, err = hashFileContext(ctx, file.Path); err != nil {
			return false, err
		}
	}
	return manifest.HasRecordWithHash(key, hash), nil
}

// uploadWithTimeout uploads one file. The timeout limits this upload only, so
// the time of a send grows with the number of files.
func uploadWithTimeout(parent context.Context, timeout time.Duration, uploader services.S3Uploader, path, s3Key string) (services.UploadResult, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return uploader.UploadFile(ctx, path, s3Key)
}

// FormatSizeForTesting makes formatSize available to tests outside this package.
func FormatSizeForTesting(bytes int64) string {
	return formatSize(bytes)
}

// formatSize formats a byte count as a human-readable size string.
func formatSize(bytes int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
	)

	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// SendError represents a failure from the FHIR transfer server.
type SendError struct {
	StatusCode int
	Message    string
	ErrorType  models.ErrorType
}

func (e *SendError) Error() string {
	return fmt.Sprintf("send failed: HTTP %d: %s", e.StatusCode, e.Message)
}

// IsRetryable reports whether a later attempt can succeed.
func (e *SendError) IsRetryable() bool {
	return e.ErrorType == models.ErrorTypeTransient
}
