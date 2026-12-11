package unit

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

const importSummaryRaw = `{"Num-Cohort-Patients":1250,"Num-Final-Patients":830,"Patient-Exclusions":{"CONSENT_FETCH":412,"DIRECT_LOAD":5,"CASCADING_DELETE":3}}`

func importSummary() *services.TORCHJobSummary {
	return &services.TORCHJobSummary{
		CohortPatients:    new(1250),
		FinalPatients:     new(830),
		PatientExclusions: map[string]int{"CONSENT_FETCH": 412, "DIRECT_LOAD": 5, "CASCADING_DELETE": 3},
		Raw:               []byte(importSummaryRaw),
	}
}

// runTORCHExtractionImport runs the TORCH import step on the CRTDL path with
// fake as the extractor and returns the job and the console log.
func runTORCHExtractionImport(t *testing.T, fake *servicestest.MockExtractor) (*models.PipelineJob, string, error) {
	t.Helper()
	return runTORCHImport(t, fake, models.InputTypeCRTDL, "")
}

// runTORCHImport runs the TORCH import step for the input type and source with
// fake as the extractor and returns the job and the console log.
func runTORCHImport(t *testing.T, fake *servicestest.MockExtractor, inputType models.InputType, source string) (*models.PipelineJob, string, error) {
	t.Helper()
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)
	pipeline.SetExtractorFactoryForTesting(func(models.TORCHConfig, *services.HTTPClient, *lib.Logger) services.Extractor {
		return fake
	})
	t.Cleanup(pipeline.ResetExtractorFactory)

	job := newImportJob(t, models.StepTorchImport, inputType, source)
	require.NoError(t, os.MkdirAll(filepath.Join(job.Config.JobsDir, job.JobID), 0o755))
	if inputType == models.InputTypeCRTDL {
		job.CRTDLPath = filepath.Join(t.TempDir(), "crtdl.json")
		require.NoError(t, os.WriteFile(job.CRTDLPath, []byte(`{"resourceType":"Parameters"}`), 0o644))
	}

	_, err := runImportStep(job, logger, nil, false)
	return job, logs.String(), err
}

func extractionMock(summary *services.TORCHJobSummary, files ...models.FHIRDataFile) *servicestest.MockExtractor {
	return &servicestest.MockExtractor{
		SubmitFunc: func(string, []string) (string, error) { return "http://torch/fhir/__status/job-1", nil },
		PollFunc:   func(string, bool) ([]string, error) { return []string{"http://torch/out.ndjson"}, nil },
		DownloadFunc: func([]string, string, bool, bool, string) ([]models.FHIRDataFile, error) {
			return files, nil
		},
		SummaryFunc: func() *services.TORCHJobSummary { return summary },
	}
}

func TestImportStep_TorchExtraction_PersistsAndLogsSummary(t *testing.T) {
	fake := extractionMock(importSummary(), models.FHIRDataFile{FileName: "1.ndjson", LineCount: 830})

	job, logs, err := runTORCHExtractionImport(t, fake)

	require.NoError(t, err)
	saved, err := os.ReadFile(filepath.Join(job.Config.JobsDir, job.JobID, "torch-job-summary.json"))
	require.NoError(t, err)
	assert.Equal(t, importSummaryRaw, string(saved))
	assert.NotContains(t, logs, "failed to save TORCH summary")
	assert.Contains(t, logs, "TORCH summary | cohort 1250, final 830, excluded: CONSENT_FETCH 412, DIRECT_LOAD 5, CASCADING_DELETE 3\n")
}

func TestImportStep_TorchExtraction_WarnsWhenSummaryHasPatientsButNoFiles(t *testing.T) {
	fake := extractionMock(importSummary())
	fake.PollFunc = func(string, bool) ([]string, error) { return nil, nil }

	_, logs, err := runTORCHExtractionImport(t, fake)

	require.NoError(t, err)
	assert.Contains(t, logs, "TORCH final patient count differs from downloaded patient bundles")
}

func TestImportStep_TorchExtraction_NoWarningWhenSummaryAndFilesAreEmpty(t *testing.T) {
	fake := extractionMock(&services.TORCHJobSummary{FinalPatients: new(0), Raw: []byte(`{"Num-Final-Patients":0}`)})
	fake.PollFunc = func(string, bool) ([]string, error) { return nil, nil }

	_, logs, err := runTORCHExtractionImport(t, fake)

	require.NoError(t, err)
	assert.NotContains(t, logs, "differs")
}

func TestImportStep_TorchExtraction_WithoutSummaryLogsNotAvailable(t *testing.T) {
	fake := extractionMock(nil, models.FHIRDataFile{FileName: "1.ndjson", LineCount: 3})

	job, logs, err := runTORCHExtractionImport(t, fake)

	require.NoError(t, err)
	assert.Contains(t, logs, "TORCH summary not available")
	assert.NoFileExists(t, filepath.Join(job.Config.JobsDir, job.JobID, "torch-job-summary.json"))
}

func TestImportStep_TorchExtraction_RetryWithoutSummaryRemovesOldSummary(t *testing.T) {
	pipeline.SetExtractorFactoryForTesting(func(models.TORCHConfig, *services.HTTPClient, *lib.Logger) services.Extractor {
		return extractionMock(nil, models.FHIRDataFile{FileName: "1.ndjson", LineCount: 830})
	})
	t.Cleanup(pipeline.ResetExtractorFactory)
	job := newImportJob(t, models.StepTorchImport, models.InputTypeCRTDL, "")
	job.CRTDLPath = filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(job.CRTDLPath, []byte(`{"resourceType":"Parameters"}`), 0o644))
	summaryPath := filepath.Join(job.Config.JobsDir, job.JobID, "torch-job-summary.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(summaryPath), 0o755))
	require.NoError(t, os.WriteFile(summaryPath, []byte(importSummaryRaw), 0o644))

	_, err := runImportStep(job, quietLogger(), nil, false)

	require.NoError(t, err)
	assert.NoFileExists(t, summaryPath)
}

func TestImportStep_TorchExtraction_WarnsWhenPatientBundleCountDiffers(t *testing.T) {
	files := []models.FHIRDataFile{
		{FileName: "1.ndjson", LineCount: 800},
		{FileName: "core.ndjson", LineCount: 40},
	}

	_, logs, err := runTORCHExtractionImport(t, extractionMock(importSummary(), files...))

	require.NoError(t, err)
	assert.Contains(t, logs, "TORCH final patient count differs from downloaded patient bundles")
	assert.Contains(t, logs, "patient_bundles 800")
}

func TestImportStep_TorchExtraction_NoWarningWhenSummaryHasNoFinalCount(t *testing.T) {
	summary := &services.TORCHJobSummary{CohortPatients: new(1250), Raw: []byte(`{"Num-Cohort-Patients":1250}`)}

	_, logs, err := runTORCHExtractionImport(t, extractionMock(summary, models.FHIRDataFile{FileName: "1.ndjson", LineCount: 830}))

	require.NoError(t, err)
	assert.NotContains(t, logs, "differs")
	assert.Contains(t, logs, "TORCH summary | cohort 1250, final unknown, excluded: none\n")
}

func TestImportStep_TorchExtraction_NoWarningWhenPatientBundleCountMatches(t *testing.T) {
	files := []models.FHIRDataFile{
		{FileName: "1.ndjson", LineCount: 830},
		{FileName: "core.ndjson", LineCount: 40},
	}

	_, logs, err := runTORCHExtractionImport(t, extractionMock(importSummary(), files...))

	require.NoError(t, err)
	assert.NotContains(t, logs, "differs")
}

func TestImportStep_TorchResultURL_PersistsLogsAndChecksSummary(t *testing.T) {
	fake := extractionMock(importSummary(), models.FHIRDataFile{FileName: "1.ndjson", LineCount: 12})

	job, logs, err := runTORCHImport(t, fake, models.InputTypeTORCHURL, "http://torch/fhir/__status/job-1")

	require.NoError(t, err)
	saved, err := os.ReadFile(filepath.Join(job.Config.JobsDir, job.JobID, "torch-job-summary.json"))
	require.NoError(t, err)
	assert.Equal(t, importSummaryRaw, string(saved))
	assert.Contains(t, logs, "cohort 1250")
	assert.Contains(t, logs, "TORCH final patient count differs from downloaded patient bundles")
}

func TestImportStep_TorchExtraction_SummaryWriteFailureWarnsAndKeepsStepSuccessful(t *testing.T) {
	fake := extractionMock(importSummary(), models.FHIRDataFile{FileName: "1.ndjson", LineCount: 830})
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)
	pipeline.SetExtractorFactoryForTesting(func(models.TORCHConfig, *services.HTTPClient, *lib.Logger) services.Extractor {
		return fake
	})
	t.Cleanup(pipeline.ResetExtractorFactory)
	job := newImportJob(t, models.StepTorchImport, models.InputTypeCRTDL, "")
	job.CRTDLPath = filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(job.CRTDLPath, []byte(`{"resourceType":"Parameters"}`), 0o644))
	// A directory at the target path makes the atomic rename fail.
	blocker := filepath.Join(job.Config.JobsDir, job.JobID, "torch-job-summary.json", "keep")
	require.NoError(t, os.MkdirAll(blocker, 0o755))

	_, err := runImportStep(job, logger, nil, false)

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "failed to remove old TORCH summary")
	assert.Contains(t, logs.String(), "failed to save TORCH summary")
}
