//go:build unix

package services

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

// AcquireJobLock attempts to acquire an exclusive lock for a job (Unix implementation)
// Returns a JobLock if successful. The job directory must exist: the lock does not create it.
// If another process holds the lock, the error wraps ErrJobLocked.
// The lock is automatically released when the JobLock is closed or the process exits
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

	// Each attempt is non-blocking; the loop retries for lockRetries*lockRetryInterval.
	// flock() is advisory - cooperating processes must check the lock
	for attempt := range lockRetries {
		err = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil || err != syscall.EWOULDBLOCK {
			break
		}
		if attempt < lockRetries-1 {
			time.Sleep(lockRetryInterval)
		}
	}
	if err != nil {
		_ = lockFile.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, fmt.Errorf("job %s is locked by another process: %w", jobID, ErrJobLocked)
		}
		return nil, fmt.Errorf("failed to acquire lock: %w", err)
	}

	lock := &JobLock{
		jobID:    jobID,
		lockFile: lockFile,
		lockPath: lockPath,
		logger:   logger,
	}

	// Write lock info
	if err := lock.writeLockInfo(); err != nil {
		logger.Warn("Failed to write lock info", "job_id", jobID, "error", err)
	}

	logger.Debug("Acquired job lock", "job_id", jobID, "pid", os.Getpid())

	return lock, nil
}

// Release releases the job lock (Unix implementation)
// Should be called when job operations are complete
func (jl *JobLock) Release() error {
	if jl.lockFile == nil {
		return nil
	}

	// Release flock
	err := syscall.Flock(int(jl.lockFile.Fd()), syscall.LOCK_UN)
	if err != nil {
		jl.logger.Warn("Failed to release flock", "job_id", jl.jobID, "error", err)
	}

	// Close lock file
	if err := jl.lockFile.Close(); err != nil {
		jl.logger.Warn("Failed to close lock file", "job_id", jl.jobID, "error", err)
		return err
	}

	jl.logger.Debug("Released job lock", "job_id", jl.jobID, "pid", os.Getpid())
	jl.lockFile = nil

	return nil
}

// IsJobLocked checks if a job is currently locked by any process (Unix implementation)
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

	err = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, fmt.Errorf("failed to test lock: %w", err)
	}

	_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
	return false, nil
}
