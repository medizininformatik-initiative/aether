package services_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// saveSnapshotJob saves a job whose configuration is the default
// configuration, changed by change, and returns the jobs directory and the job
// ID.
func saveSnapshotJob(t *testing.T, change func(*models.ProjectConfig)) (string, string) {
	t.Helper()
	jobsDir := t.TempDir()
	config := models.DefaultConfig()
	config.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport}
	config.JobsDir = jobsDir
	change(&config)
	now := time.Now()
	job := &models.PipelineJob{
		JobID:       uuid.New().String(),
		CreatedAt:   now,
		UpdatedAt:   now,
		InputSource: "/path/to/test/data",
		InputType:   models.InputTypeLocal,
		CurrentStep: string(models.StepLocalImport),
		Status:      models.JobStatusInProgress,
		Steps:       models.InitializeSteps(config.Pipeline.EnabledSteps),
		Config:      config,
	}
	require.NoError(t, services.SaveJobState(jobsDir, job))
	return jobsDir, job.JobID
}

// editRawState changes the raw JSON of the state file of the job.
func editRawState(t *testing.T, jobsDir, jobID string, change func(state map[string]any)) {
	t.Helper()
	path := services.GetStateFilePath(jobsDir, jobID)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var state map[string]any
	require.NoError(t, json.Unmarshal(data, &state))
	change(state)
	data, err = json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
}

func TestLoadJobState_GivesDefaultToKeyThatStateFileLacks(t *testing.T) {
	jobsDir, jobID := saveSnapshotJob(t, func(c *models.ProjectConfig) {
		c.Retry.MaxAttempts = 7
		c.Services.DIMP.Timeout = time.Hour
		c.Compression = models.CompressionConfig{Enabled: false, Level: "best"}
	})
	editRawState(t, jobsDir, jobID, func(state map[string]any) {
		config := state["config"].(map[string]any)
		delete(config["services"].(map[string]any)["dimp"].(map[string]any), "timeout")
		delete(config, "compression")
	})

	job, err := services.LoadJobState(jobsDir, jobID)

	require.NoError(t, err)
	defaults := models.DefaultConfig()
	assert.Equal(t, defaults.Services.DIMP.Timeout, job.Config.Services.DIMP.Timeout)
	assert.Equal(t, defaults.Compression, job.Config.Compression)
	assert.Equal(t, 7, job.Config.Retry.MaxAttempts)
}

func TestLoadJobState_KeepsExplicitZeroValues(t *testing.T) {
	jobsDir, jobID := saveSnapshotJob(t, func(c *models.ProjectConfig) {
		c.Compression.Enabled = false
		c.Services.DIMP.Timeout = 0
		c.Services.Validation.FailOnError = nil
	})

	job, err := services.LoadJobState(jobsDir, jobID)

	require.NoError(t, err)
	assert.False(t, job.Config.Compression.Enabled)
	assert.Zero(t, job.Config.Services.DIMP.Timeout)
	assert.Nil(t, job.Config.Services.Validation.FailOnError)
	assert.Equal(t, []models.StepName{models.StepLocalImport}, job.Config.Pipeline.EnabledSteps)
}

func TestLoadJobState_GivesDefaultsToStateFileWithoutConfig(t *testing.T) {
	jobsDir, jobID := saveSnapshotJob(t, func(c *models.ProjectConfig) {})
	editRawState(t, jobsDir, jobID, func(state map[string]any) { delete(state, "config") })

	job, err := services.LoadJobState(jobsDir, jobID)

	require.NoError(t, err)
	defaults := models.DefaultConfig()
	defaults.Pipeline.EnabledSteps = nil
	assert.Empty(t, models.DiffConfigKeys(defaults, job.Config))
}

func TestLoadJobState_DoesNotShareDefaultPointersBetweenLoads(t *testing.T) {
	jobsDir, jobID := saveSnapshotJob(t, func(c *models.ProjectConfig) {})
	editRawState(t, jobsDir, jobID, func(state map[string]any) {
		delete(state["config"].(map[string]any)["services"].(map[string]any), "validation")
	})

	first, err := services.LoadJobState(jobsDir, jobID)
	require.NoError(t, err)
	*first.Config.Services.Validation.FailOnError = false
	second, err := services.LoadJobState(jobsDir, jobID)

	require.NoError(t, err)
	assert.True(t, *second.Config.Services.Validation.FailOnError)
}
