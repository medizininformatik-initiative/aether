package services

import (
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// ResolvedJobStatus is the status to show the user and its display text.
type ResolvedJobStatus struct {
	Status models.JobStatus
	Text   string
}

// ResolveJobStatus reports the status to show the user, which can differ from
// the persisted status. It does not write, and it checks the job lock once.
//
// A process that dies from SIGKILL, a crash, or a power loss cannot write a
// terminal status, so its job keeps in_progress on disk. The job lock gives the
// missing fact: the kernel releases it when the owner process dies. Only
// in_progress is reinterpreted; a waiting job has no live process by design.
// If the lock check fails, the saved status stays.
func ResolveJobStatus(jobsDir string, job models.PipelineJob) ResolvedJobStatus {
	resolved := ResolvedJobStatus{Status: job.Status, Text: string(job.Status)}
	if job.Status != models.JobStatusInProgress {
		return resolved
	}
	locked, err := IsJobLocked(jobsDir, job.JobID)
	if err == nil && !locked {
		resolved.Status = models.JobStatusStopped
		resolved.Text = "stopped (process died)"
	}
	return resolved
}

// EffectiveJobStatus reports the status part of ResolveJobStatus.
func EffectiveJobStatus(jobsDir string, job models.PipelineJob) models.JobStatus {
	return ResolveJobStatus(jobsDir, job).Status
}

// EffectiveJobStatusText reports the text part of ResolveJobStatus.
func EffectiveJobStatusText(jobsDir string, job models.PipelineJob) string {
	return ResolveJobStatus(jobsDir, job).Text
}
