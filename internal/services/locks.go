package services

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

// lockRetries and lockRetryInterval absorb a lock that another process holds for
// a very short time. EffectiveJobStatus must take the lock to find out if it is
// free, so `job list` holds it for some microseconds. Without a retry, a
// `pipeline start` that runs at the same moment refuses to start. A process that
// truly runs a job holds the lock for the full run, thus this short retry does
// not weaken the guard against two runs of one job.
const (
	lockRetries       = 20
	lockRetryInterval = 5 * time.Millisecond
)

// ErrJobLocked is the error of AcquireJobLock when another process holds the lock.
var ErrJobLocked = errors.New("job is locked")

// JobLock represents a file lock for a specific job
// Prevents concurrent modification of job state by multiple processes
type JobLock struct {
	jobID    string
	lockFile *os.File
	lockPath string
	logger   *lib.Logger
}

// WithJobLock executes a function while holding a job lock
// Automatically acquires the lock, executes the function, and releases the lock
// Returns error if lock cannot be acquired or if the function returns an error
func WithJobLock(jobsDir string, jobID string, logger *lib.Logger, fn func() error) error {
	// Acquire lock
	lock, err := AcquireJobLock(jobsDir, jobID, logger)
	if err != nil {
		return err
	}
	defer func() {
		if err := lock.Release(); err != nil {
			logger.Error("Failed to release job lock", "error", err)
		}
	}()

	// Execute function with lock held
	return fn()
}

// writeLockInfo writes debug information to the lock file
func (jl *JobLock) writeLockInfo() error {
	lockInfo := fmt.Sprintf("pid=%d\ntime=%s\n", os.Getpid(), time.Now().Format(time.RFC3339))
	_ = jl.lockFile.Truncate(0)
	_, _ = jl.lockFile.Seek(0, 0)
	_, _ = jl.lockFile.WriteString(lockInfo)
	return jl.lockFile.Sync()
}

// AcquireJobLock takes an exclusive lock for a job.
// The job directory must exist: the lock does not create it.
// If another process holds the lock, the error wraps ErrJobLocked.
// The lock is released when the JobLock is released or the process exits.
func AcquireJobLock(jobsDir string, jobID string, logger *lib.Logger) (*JobLock, error) {
	jobDir := GetJobDir(jobsDir, jobID)
	lockPath := filepath.Join(jobDir, ".lock")

	if _, err := os.Stat(jobDir); err != nil {
		return nil, fmt.Errorf("job %s does not exist: %w", jobID, err)
	}

	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open lock file: %w", err)
	}

	var acquired bool
	for attempt := range lockRetries {
		acquired, err = tryLock(lockFile)
		if acquired || err != nil {
			break
		}
		if attempt < lockRetries-1 {
			time.Sleep(lockRetryInterval)
		}
	}
	if !acquired {
		_ = lockFile.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to acquire lock: %w", err)
		}
		return nil, fmt.Errorf("job %s is locked by another process: %w", jobID, ErrJobLocked)
	}

	lock := &JobLock{
		jobID:    jobID,
		lockFile: lockFile,
		lockPath: lockPath,
		logger:   logger,
	}

	if err := lock.writeLockInfo(); err != nil {
		logger.Warn("Failed to write lock info", "job_id", jobID, "error", err)
	}

	logger.Debug("Acquired job lock", "job_id", jobID, "pid", os.Getpid())

	return lock, nil
}

// Release releases the job lock.
// Call it when the job operations are complete.
func (jl *JobLock) Release() error {
	if jl.lockFile == nil {
		return nil
	}

	if err := unlock(jl.lockFile); err != nil {
		jl.logger.Warn("Failed to release lock", "job_id", jl.jobID, "error", err)
	}

	if err := jl.lockFile.Close(); err != nil {
		jl.logger.Warn("Failed to close lock file", "job_id", jl.jobID, "error", err)
		return err
	}

	jl.logger.Debug("Released job lock", "job_id", jl.jobID, "pid", os.Getpid())
	jl.lockFile = nil

	return nil
}

// IsJobLocked checks if any process holds the lock of a job.
// It takes the lock for a very short time to find out if the lock is free, and
// then releases it. AcquireJobLock retries, thus this probe does not make a
// concurrent acquisition fail. It returns an error if the check itself fails.
func IsJobLocked(jobsDir string, jobID string) (bool, error) {
	lockPath := filepath.Join(GetJobDir(jobsDir, jobID), ".lock")

	if _, err := os.Stat(lockPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("failed to check lock file: %w", err)
	}

	lockFile, err := os.Open(lockPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("failed to open lock file: %w", err)
	}
	defer func() {
		_ = lockFile.Close()
	}()

	acquired, err := tryLock(lockFile)
	if err != nil {
		return false, fmt.Errorf("failed to test lock: %w", err)
	}
	if !acquired {
		return true, nil
	}

	_ = unlock(lockFile)
	return false, nil
}
