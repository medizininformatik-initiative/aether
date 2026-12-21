package services

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

const (
	StateFileName = "state.json"
	// JobLogFileName is the per-job log file stored in the job directory.
	JobLogFileName = "job.log"
)

// StateFileOps interface for file operations in state management, allowing mocking in tests
type StateFileOps = lib.FileOps

// StateFileOpsProvider allows tests to inject mock file operations
var StateFileOpsProvider StateFileOps = lib.OSFileOps{}

// MarshalFunc is the function used to marshal job state to JSON (mockable for tests)
var MarshalFunc = func(v any, prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(v, prefix, indent)
}

// GetJobDir returns the directory path for a specific job
func GetJobDir(jobsBaseDir string, jobID string) string {
	return filepath.Join(jobsBaseDir, jobID)
}

// GetStateFilePath returns the full path to a job's state file
func GetStateFilePath(jobsBaseDir string, jobID string) string {
	return filepath.Join(GetJobDir(jobsBaseDir, jobID), StateFileName)
}

// GetJobLogFilePath returns the full path to a job's log file.
func GetJobLogFilePath(jobsBaseDir string, jobID string) string {
	return filepath.Join(GetJobDir(jobsBaseDir, jobID), JobLogFileName)
}

// LoadJobState reads a job's state from disk
// Returns error if file doesn't exist or can't be parsed
func LoadJobState(jobsBaseDir string, jobID string) (*models.PipelineJob, error) {
	data, err := readStateFile(jobsBaseDir, jobID)
	if err != nil {
		return nil, err
	}

	job := newJobDecodeTarget()
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("failed to parse job state: %w", err)
	}

	// A torch job without an input source was saved with the local_directory
	// type. The import step does not accept that type, so the job gets the type
	// of its CRTDL submission.
	if job.InputSource == "" && job.InputType == models.InputTypeLocal &&
		models.FirstImportStep(job.Config.Pipeline.EnabledSteps) == models.StepTorchImport {
		job.InputType = models.InputTypeCRTDL
	}

	// Backfill CRTDLPath for jobs saved before issue #286: when the positional
	// input was a CRTDL, InputSource held the CRTDL path. Preserve that linkage
	// so flattening still works on pre-existing jobs.
	if job.CRTDLPath == "" && job.InputType == models.InputTypeCRTDL {
		job.CRTDLPath = job.InputSource
	}

	if err := job.Validate(); err != nil {
		return nil, fmt.Errorf("invalid job state loaded from disk: %w", err)
	}

	return &job, nil
}

func readStateFile(jobsBaseDir string, jobID string) ([]byte, error) {
	data, err := os.ReadFile(GetStateFilePath(jobsBaseDir, jobID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("job not found: %s", jobID)
		}
		return nil, fmt.Errorf("failed to read job state: %w", err)
	}
	return data, nil
}

// newJobDecodeTarget returns the job that a state file decodes into. A key
// that the state file lacks keeps its default value, as in a configuration
// file. A state file from an older version of aether lacks the keys that a
// later version added. Each call allocates its own default values, so a decode
// cannot write into a value that another call shares.
func newJobDecodeTarget() models.PipelineJob {
	config := models.DefaultConfig()
	// The enabled steps of a job are explicit, as in a configuration file.
	config.Pipeline.EnabledSteps = nil
	return models.PipelineJob{Config: config}
}

// SaveJobState writes a job's state to disk with atomic write
// Uses temp file + rename for atomicity (prevents corruption if process dies mid-write)
func SaveJobState(jobsBaseDir string, job *models.PipelineJob) error {
	if err := job.Validate(); err != nil {
		return fmt.Errorf("cannot save invalid job: %w", err)
	}

	jobDir := GetJobDir(jobsBaseDir, job.JobID)
	if err := os.MkdirAll(jobDir, 0755); err != nil {
		return fmt.Errorf("failed to create job directory: %w", err)
	}

	data, err := MarshalFunc(job, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal job state: %w", err)
	}

	statePath := GetStateFilePath(jobsBaseDir, job.JobID)
	if err := lib.AtomicWriteFileWith(StateFileOpsProvider, statePath, data, 0644); err != nil {
		return fmt.Errorf("failed to save job state: %w", err)
	}

	return nil
}

// ListAllJobs scans the jobs directory and returns all job IDs
func ListAllJobs(jobsBaseDir string) ([]string, error) {
	entries, err := os.ReadDir(jobsBaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("failed to read jobs directory: %w", err)
	}

	var jobIDs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		jobID := entry.Name()
		statePath := GetStateFilePath(jobsBaseDir, jobID)
		if _, err := os.Stat(statePath); err == nil {
			jobIDs = append(jobIDs, jobID)
		}
	}

	return jobIDs, nil
}

// DeleteJob removes a job's directory and all its data
// WARNING: This is destructive and cannot be undone
func DeleteJob(jobsBaseDir string, jobID string) error {
	jobDir := GetJobDir(jobsBaseDir, jobID)

	if _, err := os.Stat(jobDir); os.IsNotExist(err) {
		return fmt.Errorf("job not found: %s", jobID)
	}

	if err := os.RemoveAll(jobDir); err != nil {
		return fmt.Errorf("failed to delete job: %w", err)
	}

	return nil
}
