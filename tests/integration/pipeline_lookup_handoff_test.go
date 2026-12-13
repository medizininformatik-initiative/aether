package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// lookupRecordingStep records the lookup file in the step context.
type lookupRecordingStep struct {
	name   models.StepName
	lookup *services.LookupFile
}

func (s *lookupRecordingStep) Name() models.StepName { return s.name }

func (s *lookupRecordingStep) Run(ctx *pipeline.StepContext) (pipeline.StepResult, error) {
	s.lookup = ctx.Lookup
	return pipeline.StepResult{}, nil
}

func TestRunLoop_HandsOptionsLookupToStepContext(t *testing.T) {
	first := &lookupRecordingStep{name: models.StepLocalImport}
	second := &lookupRecordingStep{name: models.StepDIMP}
	job := testhelpers.SeamLoopJob(t, map[models.StepName]pipeline.Step{
		models.StepLocalImport: first,
		models.StepDIMP:        second,
	})
	lookup := &services.LookupFile{Version: "v1"}

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{Lookup: lookup})

	require.NoError(t, err)
	assert.Same(t, lookup, first.lookup)
	assert.Same(t, lookup, second.lookup)
}

func TestRunLoop_LeavesStepContextLookupNilWithoutOption(t *testing.T) {
	step := &lookupRecordingStep{name: models.StepLocalImport}
	job := testhelpers.SeamJobWithSteps(t, []models.StepName{models.StepLocalImport},
		map[models.StepName]pipeline.Step{models.StepLocalImport: step})

	_, err := pipeline.RunLoop(job, testhelpers.SeamLogger(), pipeline.RunOptions{})

	require.NoError(t, err)
	assert.Nil(t, step.lookup)
}

// flatteningLookupHandoffJob builds a flattening job whose lookup file does not
// exist. It returns the job, its directory and the lookup tables that match the
// CRTDL of the job.
func flatteningLookupHandoffJob(t *testing.T) (*models.PipelineJob, string, *services.LookupFile) {
	t.Helper()
	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "test-lookup-handoff")
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0o755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	existingLookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, existingLookupPath, "https://example.com/Patient", "Patient")
	lookup, err := services.LoadLookupFile(existingLookupPath)
	require.NoError(t, err)

	patient := map[string]any{"resourceType": "Patient", "id": "1"}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", "different-group-id")
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{testhelpers.MakeBundle("b1", patient, prov)})

	missingLookupPath := filepath.Join(tempDir, "absent.json")
	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), missingLookupPath, crtdlPath)
	return job, jobDir, lookup
}

func TestFlatteningStep_UsesLookupOfContextWithoutReadingFile(t *testing.T) {
	job, jobDir, lookup := flatteningLookupHandoffJob(t)

	err := pipeline.RunStep(models.StepFlattening, &pipeline.StepContext{
		Job:    job,
		Layout: services.NewJobLayoutForDir(jobDir, job.Config.Pipeline.EnabledSteps),
		Logger: testhelpers.CreateFlatteningTestLogger(),
		Lookup: lookup,
	})

	require.NoError(t, err)
}

func TestFlatteningStep_LoadsLookupFileWhenContextHasNoLookup(t *testing.T) {
	job, jobDir, _ := flatteningLookupHandoffJob(t)

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, testhelpers.CreateFlatteningTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load lookup tables")
}

func TestFlatteningStep_LogsPathAndVersionOfLookupFile(t *testing.T) {
	job, jobDir, lookup := flatteningLookupHandoffJob(t)
	lookup.Version = "lookup-v7"
	var logs bytes.Buffer

	err := pipeline.RunStep(models.StepFlattening, &pipeline.StepContext{
		Job:    job,
		Layout: services.NewJobLayoutForDir(jobDir, job.Config.Pipeline.EnabledSteps),
		Logger: lib.NewLoggerWithWriter(lib.LogLevelInfo, &logs),
		Lookup: lookup,
	})

	require.NoError(t, err)
	assert.Contains(t, logs.String(), job.Config.Services.Flattening.LookupPath)
	assert.Contains(t, logs.String(), "lookup-v7")
}

func TestFlatteningStep_LogsNoVersionForArrayFormLookupFile(t *testing.T) {
	job, jobDir, lookup := flatteningLookupHandoffJob(t)
	lookup.Version = ""
	var logs bytes.Buffer

	err := pipeline.RunStep(models.StepFlattening, &pipeline.StepContext{
		Job:    job,
		Layout: services.NewJobLayoutForDir(jobDir, job.Config.Pipeline.EnabledSteps),
		Logger: lib.NewLoggerWithWriter(lib.LogLevelInfo, &logs),
		Lookup: lookup,
	})

	require.NoError(t, err)
	line := logLineContaining(t, logs.String(), "Using lookup file")
	assert.Contains(t, line, job.Config.Services.Flattening.LookupPath)
	assert.NotRegexp(t, ` version( |\]|$)`, line)
}

func logLineContaining(t *testing.T, logs, text string) string {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, text) {
			return line
		}
	}
	t.Fatalf("no log line contains %q in:\n%s", text, logs)
	return ""
}
