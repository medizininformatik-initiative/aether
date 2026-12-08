package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// SendManifest records the uploads of a send that the target accepted. Files
// maps the name of a file to its record. The manifest does not check the
// target, so a record does not show that the file is there now.
type SendManifest struct {
	JobID       string                    `json:"job_id"`
	Target      SendTarget                `json:"target"`
	StartedAt   time.Time                 `json:"started_at"`
	CompletedAt *time.Time                `json:"completed_at,omitempty"`
	Files       map[string]SendFileRecord `json:"files"`
}

// SendTarget identifies where the files of a send go. transfer_load sets URL
// (the server URL) and ProjectIdentifier. s3_upload sets Bucket, Region, and
// URL to the S3 endpoint that the client uses, also when the endpoint comes
// from the environment. URL is empty for the AWS endpoint of the region.
type SendTarget struct {
	URL               string `json:"url,omitempty"`
	ProjectIdentifier string `json:"project_identifier,omitempty"`
	Bucket            string `json:"bucket,omitempty"`
	Region            string `json:"region,omitempty"`
}

// SendFileRecord is one upload of a file that the target accepted. SHA256 is
// the hash of the file content at upload. The content depends on the send
// mode. transfer_load hashes the decompressed content that goes into the zip
// archive. s3_upload hashes the raw bytes of the file that it uploads. A send
// compares only the records of its own mode.
type SendFileRecord struct {
	SHA256     string    `json:"sha256"`
	UploadedAt time.Time `json:"uploaded_at"`
}

// NewSendManifest creates an empty manifest for a send of the job to the
// target.
func NewSendManifest(jobID string, target SendTarget) *SendManifest {
	return &SendManifest{
		JobID:     jobID,
		Target:    target,
		StartedAt: time.Now(),
		Files:     map[string]SendFileRecord{},
	}
}

// IsFor reports whether the manifest records a send of the job to the target.
// The records of another job or target say nothing about the files there.
func (m *SendManifest) IsFor(jobID string, target SendTarget) bool {
	return m.JobID == jobID && m.Target == target
}

// HasRecord reports whether the manifest records an upload of the file.
func (m *SendManifest) HasRecord(name string) bool {
	_, ok := m.Files[name]
	return ok
}

// HasRecordWithHash reports whether the manifest has a record of an upload of
// the file with this hash, which the target accepted in an earlier run.
func (m *SendManifest) HasRecordWithHash(name, sha256 string) bool {
	record, ok := m.Files[name]
	return ok && record.SHA256 == sha256
}

// Record records that the target accepted an upload of the file with this
// hash.
func (m *SendManifest) Record(name, sha256 string) {
	if m.Files == nil {
		m.Files = map[string]SendFileRecord{}
	}
	m.Files[name] = SendFileRecord{SHA256: sha256, UploadedAt: time.Now()}
}

// MarkCompleted records that the send is complete.
func (m *SendManifest) MarkCompleted() {
	now := time.Now()
	m.CompletedAt = &now
}

// SaveSendManifest writes the manifest to disk with an atomic write.
func SaveSendManifest(manifest *SendManifest, path string) error {
	return writeJSONAtomic(manifest, path)
}

// ErrOldSendManifestFormat is the error of LoadSendManifest for an s3_upload
// manifest of an older version, which lists the files in a JSON array.
var ErrOldSendManifestFormat = errors.New("send manifest has an old format")

// LoadSendManifest loads a manifest from disk.
// Returns nil (no error) if the file does not exist. Returns
// ErrOldSendManifestFormat for a manifest of an older version.
func LoadSendManifest(path string) (*SendManifest, error) {
	manifest, err := readJSONIfExists[SendManifest](path)
	if err != nil && hasFilesArray(path) {
		return nil, fmt.Errorf("%w: %s", ErrOldSendManifestFormat, path)
	}
	return manifest, err
}

// hasFilesArray reports whether the JSON file has "files" as an array.
func hasFilesArray(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var probe struct {
		Files json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return false
	}
	return bytes.HasPrefix(bytes.TrimSpace(probe.Files), []byte("["))
}

// GetTransferManifestPath returns the path to the transfer manifest file for a job.
func GetTransferManifestPath(jobDir string) string {
	return filepath.Join(jobDir, "transfer_manifest.json")
}

// GetUploadManifestPath returns the path to the upload manifest file for a job.
func GetUploadManifestPath(jobDir string) string {
	return filepath.Join(jobDir, "upload_manifest.json")
}

// writeJSONAtomic writes the value as indented JSON to a temp file and renames
// it over the target, so a reader never sees a partial file.
func writeJSONAtomic(value any, path string) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal manifest: %w", err)
	}

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write manifest temp file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("failed to rename manifest file: %w", err)
	}

	return nil
}

// readJSONIfExists reads the JSON file into a new value. It returns nil (no
// error) if the file does not exist.
func readJSONIfExists[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read manifest: %w", err)
	}

	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("failed to parse manifest: %w", err)
	}

	return &value, nil
}
