package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func cohortJobConfig(t *testing.T) models.ProjectConfig {
	t.Helper()
	root := t.TempDir()
	return models.ProjectConfig{
		JobsDir:  filepath.Join(root, "jobs"),
		Pipeline: models.PipelineConfig{EnabledSteps: []models.StepName{models.StepLocalImport}},
		Services: models.ServiceConfig{LocalImport: models.LocalImportConfig{Dir: filepath.Join(root, "in")}},
	}
}

func TestCreateJob_WithCohortWritesItIntoJobDirectory(t *testing.T) {
	config := cohortJobConfig(t)
	content := []byte("pat-alpha-7f3\r\n\nPatient/pat-bravo-9c1\n")
	jobID := models.GenerateJobID()

	job, err := pipeline.CreateJob(jobID, "", "", config, lib.NewLogger(lib.LogLevelError), pipeline.WithCohort(content))

	require.NoError(t, err)
	wantPath := filepath.Join(services.GetJobDir(config.JobsDir, jobID), "cohort.txt")
	assert.Equal(t, wantPath, job.CohortPath)

	copied, err := os.ReadFile(wantPath)
	require.NoError(t, err)
	assert.Equal(t, content, copied)
	info, err := os.Stat(wantPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	loaded, err := pipeline.LoadJob(config.JobsDir, jobID)
	require.NoError(t, err)
	assert.Equal(t, wantPath, loaded.CohortPath)

	state, err := os.ReadFile(services.GetStateFilePath(config.JobsDir, jobID))
	require.NoError(t, err)
	assert.NotContains(t, string(state), "pat-alpha-7f3")
	assert.NotContains(t, string(state), "pat-bravo-9c1")
}

func TestCreateJob_WithoutCohortFileLeavesNoCohortInState(t *testing.T) {
	config := cohortJobConfig(t)
	jobID := models.GenerateJobID()

	job, err := pipeline.CreateJob(jobID, "", "", config, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Empty(t, job.CohortPath)
	state, err := os.ReadFile(services.GetStateFilePath(config.JobsDir, jobID))
	require.NoError(t, err)
	assert.NotContains(t, string(state), "cohort")
	_, statErr := os.Stat(filepath.Join(services.GetJobDir(config.JobsDir, jobID), "cohort.txt"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestCreateJob_CohortThatCannotBeWrittenFailsWithoutPatientIDs(t *testing.T) {
	config := cohortJobConfig(t)
	jobID := models.GenerateJobID()
	// A directory at the path of the copy makes the write fail.
	require.NoError(t, os.MkdirAll(filepath.Join(services.GetJobDir(config.JobsDir, jobID), "cohort.txt"), 0o755))

	job, err := pipeline.CreateJob(jobID, "", "", config, lib.NewLogger(lib.LogLevelError),
		pipeline.WithCohort([]byte("pat-alpha-7f3\nPatient/pat-bravo-9c1\n")))

	require.Error(t, err)
	assert.Nil(t, job)
	assert.Contains(t, err.Error(), "failed to save cohort file to job directory")
	assert.NotContains(t, err.Error(), "pat-alpha-7f3")
	assert.NotContains(t, err.Error(), "pat-bravo-9c1")
	_, statErr := os.Stat(services.GetStateFilePath(config.JobsDir, jobID))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "a job without its cohort must not be saved")
}
