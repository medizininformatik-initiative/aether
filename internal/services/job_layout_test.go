package services_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// TestJobLayout_OutputDir verifies each step resolves to its canonical output directory.
func TestJobLayout_OutputDir(t *testing.T) {
	layout := services.NewJobLayout("/tmp/jobs", "job-1", nil)

	cases := []struct {
		step models.StepName
		want string
	}{
		{models.StepTorchImport, "/tmp/jobs/job-1/import"},
		{models.StepLocalImport, "/tmp/jobs/job-1/import"},
		{models.StepHttpImport, "/tmp/jobs/job-1/import"},
		{models.StepDIMP, "/tmp/jobs/job-1/dimp"},
		{models.StepValidation, "/tmp/jobs/job-1/validation"},
		{models.StepFlattening, "/tmp/jobs/job-1/csv"},
		{models.StepSend, "/tmp/jobs/job-1/send"},
		{models.StepWait, "/tmp/jobs/job-1"},
	}
	for _, c := range cases {
		t.Run(string(c.step), func(t *testing.T) {
			assert.Equal(t, c.want, layout.OutputDir(c.step))
		})
	}
}

// TestJobLayout_InputDir_NoWait verifies input resolution skips transparent steps
// (validation) and falls back to the job dir when no producer precedes the step.
func TestJobLayout_InputDir_NoWait(t *testing.T) {
	cases := []struct {
		name  string
		steps []models.StepName
		step  models.StepName
		want  string
	}{
		{"first step reads job dir", []models.StepName{models.StepLocalImport, models.StepDIMP}, models.StepLocalImport, "/tmp/jobs/job-1"},
		{"dimp reads import", []models.StepName{models.StepLocalImport, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1/import"},
		{"skips validation", []models.StepName{models.StepLocalImport, models.StepValidation, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1/import"},
		{"no producer falls back to job dir", []models.StepName{models.StepValidation, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			layout := services.NewJobLayout("/tmp/jobs", "job-1", c.steps)
			assert.Equal(t, c.want, layout.InputDir(c.step))
		})
	}
}

// TestJobLayout_ViewDefinitionsDir verifies the flattening view-definitions dir.
func TestJobLayout_ViewDefinitionsDir(t *testing.T) {
	layout := services.NewJobLayout("/tmp/jobs", "job-1", nil)
	assert.Equal(t, "/tmp/jobs/job-1/viewdefinitions", layout.ViewDefinitionsDir())
}

// TestJobLayout_WaitDir verifies the wait override dir for a wait step at a given
// index, and that an invalid placement (first step / no producer) errors.
func TestJobLayout_WaitDir(t *testing.T) {
	t.Run("wait after import", func(t *testing.T) {
		layout := services.NewJobLayout("/tmp/jobs", "job-1", []models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP})
		dir, err := layout.WaitDir(1)
		assert.NoError(t, err)
		assert.Equal(t, "/tmp/jobs/job-1/import_wait", dir)
	})
	t.Run("wait after validation", func(t *testing.T) {
		layout := services.NewJobLayout("/tmp/jobs", "job-1", []models.StepName{models.StepLocalImport, models.StepValidation, models.StepWait, models.StepDIMP})
		dir, err := layout.WaitDir(2)
		assert.NoError(t, err)
		assert.Equal(t, "/tmp/jobs/job-1/validation_wait", dir)
	})
	t.Run("wait as first step errors", func(t *testing.T) {
		layout := services.NewJobLayout("/tmp/jobs", "job-1", []models.StepName{models.StepWait, models.StepDIMP})
		_, err := layout.WaitDir(0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be first")
	})
}

// TestJobLayout_InputDir_Wait verifies a wait override is named after the step it
// immediately follows, so the reader matches the path the paused pipeline tells
// the user to populate — including when that step is transparent (validation).
func TestJobLayout_InputDir_Wait(t *testing.T) {
	cases := []struct {
		name  string
		steps []models.StepName
		step  models.StepName
		want  string
	}{
		{"wait after import", []models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1/import_wait"},
		{"wait after validation", []models.StepName{models.StepLocalImport, models.StepValidation, models.StepWait, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1/validation_wait"},
		{"transparent step after wait", []models.StepName{models.StepLocalImport, models.StepWait, models.StepValidation, models.StepFlattening}, models.StepFlattening, "/tmp/jobs/job-1/import_wait"},
		{"degenerate leading waits fall back", []models.StepName{models.StepWait, models.StepWait, models.StepDIMP}, models.StepDIMP, "/tmp/jobs/job-1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			layout := services.NewJobLayout("/tmp/jobs", "job-1", c.steps)
			assert.Equal(t, c.want, layout.InputDir(c.step))
		})
	}
}

// TestJobLayout_OutputDirsFrom verifies the output directories of a step and of
// every later step, with each directory once and never the job root.
func TestJobLayout_OutputDirsFrom(t *testing.T) {
	steps := []models.StepName{
		models.StepLocalImport, models.StepDIMP, models.StepValidation,
		models.StepWait, models.StepFlattening, models.StepSend,
	}
	cases := []struct {
		name string
		from models.StepName
		want []string
	}{
		{"from dimp", models.StepDIMP, []string{
			"/tmp/jobs/job-1/dimp", "/tmp/jobs/job-1/validation", "/tmp/jobs/job-1/csv", "/tmp/jobs/job-1/send",
		}},
		{"from the first step", models.StepLocalImport, []string{
			"/tmp/jobs/job-1/import", "/tmp/jobs/job-1/dimp", "/tmp/jobs/job-1/validation", "/tmp/jobs/job-1/csv", "/tmp/jobs/job-1/send",
		}},
		{"from the last step", models.StepSend, []string{"/tmp/jobs/job-1/send"}},
		{"from a wait step", models.StepWait, []string{"/tmp/jobs/job-1/csv", "/tmp/jobs/job-1/send"}},
		{"unknown step", models.StepName("bogus"), nil},
		{"step that is not enabled", models.StepHttpImport, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			layout := services.NewJobLayout("/tmp/jobs", "job-1", steps)
			assert.Equal(t, c.want, layout.OutputDirsFrom(c.from))
		})
	}
}

func TestJobLayout_OutputDirsFrom_ListsEachDirectoryOnce(t *testing.T) {
	layout := services.NewJobLayout("/tmp/jobs", "job-1", []models.StepName{
		models.StepLocalImport, models.StepHttpImport, models.StepDIMP,
	})

	assert.Equal(t, []string{"/tmp/jobs/job-1/import", "/tmp/jobs/job-1/dimp"}, layout.OutputDirsFrom(models.StepLocalImport))
}

func TestJobLayout_OutputDirsFrom_NeverReturnsTheJobRoot(t *testing.T) {
	layout := services.NewJobLayout("/tmp/jobs", "job-1", []models.StepName{models.StepLocalImport, models.StepWait})

	assert.NotContains(t, layout.OutputDirsFrom(models.StepLocalImport), layout.JobDir())
	assert.Empty(t, layout.OutputDirsFrom(models.StepWait))
}

// TestJobLayout_WaitDirsAfter verifies the wait directories of the wait steps
// after a step.
func TestJobLayout_WaitDirsAfter(t *testing.T) {
	cases := []struct {
		name  string
		steps []models.StepName
		from  models.StepName
		want  []string
	}{
		{
			"later wait step",
			[]models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP, models.StepWait, models.StepFlattening},
			models.StepDIMP,
			[]string{"/tmp/jobs/job-1/dimp_wait"},
		},
		{
			"every later wait step",
			[]models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP, models.StepWait, models.StepFlattening},
			models.StepLocalImport,
			[]string{"/tmp/jobs/job-1/import_wait", "/tmp/jobs/job-1/dimp_wait"},
		},
		{
			"no later wait step",
			[]models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP},
			models.StepDIMP,
			nil,
		},
		{
			"wait step that follows a validation step",
			[]models.StepName{models.StepLocalImport, models.StepDIMP, models.StepValidation, models.StepWait, models.StepFlattening},
			models.StepDIMP,
			[]string{"/tmp/jobs/job-1/validation_wait"},
		},
		{
			"unknown step",
			[]models.StepName{models.StepLocalImport, models.StepWait, models.StepDIMP},
			models.StepName("bogus"),
			nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			layout := services.NewJobLayout("/tmp/jobs", "job-1", c.steps)
			assert.Equal(t, c.want, layout.WaitDirsAfter(c.from))
		})
	}
}
