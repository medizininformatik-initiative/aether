package models_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestCanRunStep_ImportStepsNeedNoPrerequisite(t *testing.T) {
	for _, step := range []models.StepName{models.StepTorchImport, models.StepLocalImport, models.StepHttpImport} {
		job := createTestJob([]models.StepName{step})

		canRun, prerequisite := models.CanRunStep(job, step)

		assert.True(t, canRun, step)
		assert.Equal(t, models.StepName(""), prerequisite, step)
	}
}

func TestCanRunStep_OtherStepsNeedACompletedImport(t *testing.T) {
	for _, step := range []models.StepName{models.StepDIMP, models.StepValidation, models.StepFlattening, models.StepWait, models.StepSend} {
		job := createTestJob([]models.StepName{models.StepLocalImport, step})

		canRun, prerequisite := models.CanRunStep(job, step)
		assert.False(t, canRun, step)
		assert.Equal(t, models.StepName("import"), prerequisite, step)

		importStep, _ := models.GetStepByName(job, models.StepLocalImport)
		job = models.ReplaceStep(job, models.CompleteStep(importStep, 1, 1))

		canRun, prerequisite = models.CanRunStep(job, step)
		assert.True(t, canRun, step)
		assert.Equal(t, models.StepName(""), prerequisite, step)
	}
}

func TestCanRunStep_AcceptsEachImportStepType(t *testing.T) {
	for _, step := range []models.StepName{models.StepTorchImport, models.StepLocalImport, models.StepHttpImport} {
		job := createTestJob([]models.StepName{step, models.StepDIMP})
		imp, _ := models.GetStepByName(job, step)
		job = models.ReplaceStep(job, models.CompleteStep(imp, 1, 1))

		canRun, _ := models.CanRunStep(job, models.StepDIMP)

		assert.True(t, canRun, step)
	}
}

func TestCanRunStep_ImportNotCompletedBlocks(t *testing.T) {
	job := createTestJob([]models.StepName{models.StepLocalImport, models.StepDIMP})
	imp, _ := models.GetStepByName(job, models.StepLocalImport)
	imp = models.StartStep(imp)
	job = models.ReplaceStep(job, imp)

	canRun, _ := models.CanRunStep(job, models.StepDIMP)

	assert.False(t, canRun)
}

func TestCanRunStep_UnknownStepHasNoPrerequisite(t *testing.T) {
	job := createTestJob([]models.StepName{models.StepLocalImport})

	canRun, prerequisite := models.CanRunStep(job, models.StepName("unknown"))

	assert.True(t, canRun)
	assert.Equal(t, models.StepName(""), prerequisite)
}

// Integration test: Full pipeline flow
func TestValidation_PipelineSequence(t *testing.T) {
	// Full pipeline: Import -> DIMP -> Flattening
	job := createTestJob([]models.StepName{
		models.StepLocalImport,
		models.StepDIMP,
		models.StepFlattening,
	})

	// Initially, only import can run
	canRun, _ := models.CanRunStep(job, models.StepLocalImport)
	assert.True(t, canRun)

	canRun, prereq := models.CanRunStep(job, models.StepDIMP)
	assert.False(t, canRun)
	assert.Equal(t, models.StepName("import"), prereq) // Returns "import" placeholder

	// Complete import
	importStep, _ := models.GetStepByName(job, models.StepLocalImport)
	importStep = models.CompleteStep(importStep, 10, 1000)
	job = models.ReplaceStep(job, importStep)

	// Now DIMP can run
	canRun, _ = models.CanRunStep(job, models.StepDIMP)
	assert.True(t, canRun)

}

// Helper: Create a test job with given steps
func createTestJob(steps []models.StepName) models.PipelineJob {
	now := time.Now()
	return models.PipelineJob{
		JobID:       "test-job-123",
		CreatedAt:   now,
		UpdatedAt:   now,
		InputSource: "/test/input",
		InputType:   models.InputTypeLocal,
		CurrentStep: string(steps[0]),
		Status:      models.JobStatusInProgress,
		Steps:       models.InitializeSteps(steps),
		Config: models.ProjectConfig{
			Pipeline: models.PipelineConfig{
				EnabledSteps: steps,
			},
		},
	}
}
