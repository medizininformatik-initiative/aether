package unit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

// These tests exercise the interface seams: each pipeline step reaches its
// service client through a factory that can be swapped for a fake adapter, so
// the step is testable without a live service.

func TestDIMPStep_UsesFakeDIMPProcessor(t *testing.T) {
	mock := &servicestest.MockDIMPProcessor{
		PseudonymizeFunc: func(r map[string]any) (map[string]any, error) {
			r["id"] = "fake-" + fmt.Sprint(r["id"])
			return r, nil
		},
	}
	pipeline.SetDIMPFactoryForTesting(func(_ models.DIMPConfig, _ []byte, _ *services.HTTPClient, _ *lib.Logger) services.DIMPProcessor {
		return mock
	})
	defer pipeline.ResetDIMPFactory()

	tmpDir := t.TempDir()
	job := createDIMPTestJob("http://unused-by-fake")
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeDIMPNDJSON(t, filepath.Join(importDir, "patients.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	require.NoError(t, runPipelineStep(models.StepDIMP, job, tmpDir, createDIMPTestLogger()))

	require.NotEmpty(t, mock.Calls, "step must call the injected fake, not a real client")
	out := readDIMPNDJSON(t, filepath.Join(tmpDir, "dimp", "dimped_patients.ndjson"))
	require.Len(t, out, 1)
	assert.Equal(t, "fake-p1", out[0]["id"])
}

func TestDIMPStep_PassesAnonymizationConfigToFactory(t *testing.T) {
	tmpDir := t.TempDir()
	anonPath := filepath.Join(tmpDir, "anonymization.yaml")
	require.NoError(t, os.WriteFile(anonPath, []byte("fhirVersion: R4\n"), 0644))

	var gotConfig []byte
	mock := &servicestest.MockDIMPProcessor{}
	pipeline.SetDIMPFactoryForTesting(func(_ models.DIMPConfig, anonymizationConfig []byte, _ *services.HTTPClient, _ *lib.Logger) services.DIMPProcessor {
		gotConfig = anonymizationConfig
		return mock
	})
	defer pipeline.ResetDIMPFactory()

	job := createDIMPTestJob("http://unused-by-fake")
	job.Config.Services.DIMP.AnonymizationConfig = anonPath
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeDIMPNDJSON(t, filepath.Join(importDir, "patients.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	require.NoError(t, runPipelineStep(models.StepDIMP, job, tmpDir, createDIMPTestLogger()))

	require.NotEmpty(t, mock.Calls, "step must call the injected fake")
	assert.Equal(t, "fhirVersion: R4\n", string(gotConfig), "step must pass the anonymization YAML to the client")
}

// An empty file gives the service no rules. Silence would let the service apply
// its own file instead, thus the step stops.
func TestDIMPStep_EmptyAnonymizationConfigFails(t *testing.T) {
	tmpDir := t.TempDir()
	anonPath := filepath.Join(tmpDir, "anonymization.yaml")
	require.NoError(t, os.WriteFile(anonPath, nil, 0644))

	job := createDIMPTestJob("http://dimp.invalid")
	job.Config.Services.DIMP.AnonymizationConfig = anonPath

	err := runPipelineStep(models.StepDIMP, job, tmpDir, createDIMPTestLogger())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "anonymization config")
	assert.Contains(t, err.Error(), "empty")
}

// The step fails in client construction, before it reads any input files.
func TestDIMPStep_UnreadableAnonymizationConfigFails(t *testing.T) {
	tmpDir := t.TempDir()
	job := createDIMPTestJob("http://dimp.invalid")
	job.Config.Services.DIMP.AnonymizationConfig = filepath.Join(tmpDir, "does-not-exist.yaml")

	err := runPipelineStep(models.StepDIMP, job, tmpDir, createDIMPTestLogger())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "anonymization config")
}

func TestValidationStep_UsesFakeValidator(t *testing.T) {
	mock := &servicestest.MockResourceValidator{
		ValidateFunc: func(map[string]any) (*services.ValidationResult, error) {
			return &services.ValidationResult{OperationOutcome: map[string]any{
				"resourceType": "OperationOutcome",
				"issue":        []map[string]any{{"severity": "information", "code": "informational"}},
			}}, nil
		},
	}
	pipeline.SetResourceValidatorFactoryForTesting(func(_ string, _ *services.HTTPClient, _ *lib.Logger) services.ResourceValidator {
		return mock
	})
	defer pipeline.ResetResourceValidatorFactory()

	tmpDir := t.TempDir()
	job := createValidationTestJob("http://unused-by-fake")
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeValidationNDJSON(t, filepath.Join(importDir, "Patient.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	require.NoError(t, runPipelineStep(models.StepValidation, job, tmpDir, createValidationTestLogger()))
	assert.NotEmpty(t, mock.Calls, "step must call the injected fake validator")
}

func TestValidationStep_GivesValidatorHTTPClientTheConfiguredTimeout(t *testing.T) {
	var gotClient *services.HTTPClient
	pipeline.SetResourceValidatorFactoryForTesting(func(_ string, httpClient *services.HTTPClient, _ *lib.Logger) services.ResourceValidator {
		gotClient = httpClient
		return &servicestest.MockResourceValidator{}
	})
	defer pipeline.ResetResourceValidatorFactory()

	tmpDir := t.TempDir()
	job := createValidationTestJob("http://unused-by-fake")
	job.Config.Services.Validation.Timeout = 7 * time.Minute
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeValidationNDJSON(t, filepath.Join(importDir, "Patient.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	require.NoError(t, runPipelineStep(models.StepValidation, job, tmpDir, createValidationTestLogger()))
	require.NotNil(t, gotClient)
	assert.Equal(t, 7*time.Minute, gotClient.Timeout())
}

// TestImportStep_TorchExtraction_UsesFakeExtractor drives the TORCH import path
// through a fake Extractor and asserts the step's orchestration wiring: the
// submit URL is parsed into the persisted job handle, that handle drives the
// poll, and the poll's file URLs drive the download whose files surface in the
// completed step. Nothing here talks to a real TORCH server.
func TestImportStep_TorchExtraction_UsesFakeExtractor(t *testing.T) {
	tmpDir := t.TempDir()
	logger := lib.NewLogger(lib.LogLevelInfo)

	// The CRTDL file only needs to exist to pass import-source validation;
	// the fake extractor never reads its contents.
	crtdlPath := filepath.Join(tmpDir, "crtdl.json")
	require.NoError(t, os.WriteFile(crtdlPath, []byte(`{"resourceType":"Parameters"}`), 0644))

	var (
		submittedCRTDL string
		polledURL      string
		downloadedURLs []string
		downloadDir    string
	)
	fake := &servicestest.MockExtractor{
		SubmitFunc: func(path string, _ []string) (string, error) {
			submittedCRTDL = path
			return "http://torch/fhir/__status/job-777", nil
		},
		PollFunc: func(url string, _ bool) ([]string, error) {
			polledURL = url
			return []string{"http://torch/out-1.ndjson"}, nil
		},
		DownloadFunc: func(urls []string, destDir string, _, _ bool, _ string) ([]models.FHIRDataFile, error) {
			downloadedURLs = urls
			downloadDir = destDir
			return []models.FHIRDataFile{{FileName: "out-1.ndjson", FileSize: 42}}, nil
		},
	}
	pipeline.SetExtractorFactoryForTesting(func(models.TORCHConfig, *services.HTTPClient, *lib.Logger) services.Extractor {
		return fake
	})
	defer pipeline.ResetExtractorFactory()

	job := &models.PipelineJob{
		JobID:       "11111111-1111-1111-1111-111111111111",
		InputType:   models.InputTypeCRTDL,
		CRTDLPath:   crtdlPath,
		CurrentStep: string(models.StepTorchImport),
		Status:      models.JobStatusPending,
		Steps:       models.InitializeSteps([]models.StepName{models.StepTorchImport}),
		Config: models.ProjectConfig{
			JobsDir: tmpDir,
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{models.StepTorchImport},
			},
		},
	}

	updatedJob, err := runImportStep(job, logger, nil, false)
	require.NoError(t, err)
	require.NotNil(t, updatedJob)

	// Submit received the CRTDL path, and its status URL was parsed and persisted
	// as the resumable job handle.
	assert.Equal(t, crtdlPath, submittedCRTDL)
	assert.Equal(t, "job-777", job.TORCHJobID)
	assert.Equal(t, "http://torch/fhir/__status/job-777", job.TORCHExtractionURL)

	// The persisted URL drove the poll, and the poll's URLs drove the download
	// into the step's import directory.
	assert.Equal(t, "http://torch/fhir/__status/job-777", polledURL)
	assert.Equal(t, []string{"http://torch/out-1.ndjson"}, downloadedURLs)
	assert.NotEmpty(t, downloadDir)

	// The downloaded file surfaces in the completed import step.
	importStep, found := models.GetStepByName(*updatedJob, models.StepTorchImport)
	require.True(t, found)
	assert.Equal(t, models.StepStatusCompleted, importStep.Status)
	assert.Equal(t, 1, importStep.FilesProcessed)
}

// newFlatteningStepFixture installs fake as the flattener of the flattening
// step and writes one provenance-linked Patient into the import directory of a
// job. It returns the job and its directory.
// installFakeFlattener makes the flattening step use fake until the test ends.
func installFakeFlattener(t *testing.T, fake services.Flattener) {
	t.Helper()
	pipeline.SetFlattenerFactoryForTesting(
		func(models.FlatteningConfig, models.RetryConfig, *http.Transport, *lib.Logger) services.Flattener {
			return fake
		},
	)
	t.Cleanup(pipeline.ResetFlattenerFactory)
}

func newFlatteningStepFixture(t *testing.T, fake services.Flattener) (*models.PipelineJob, string) {
	t.Helper()
	installFakeFlattener(t, fake)

	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "flatten-seam-job")
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "crtdl.json")
	writeTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)
	lookupPath := filepath.Join(tempDir, "lookup.json")
	writeTestLookupTable(t, lookupPath, profileURL, "Patient")

	patient := map[string]any{
		"resourceType": "Patient",
		"id":           "1",
		"meta":         map[string]any{"profile": []any{profileURL}},
	}
	prov := makeProvenance("prov-1", "Patient/1", groupID)
	writeTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), []map[string]any{makeBundle("b1", patient, prov)})

	// A dummy (well-formed but unused) service URL: config validation runs, but
	// the fake replaces the HTTP round-trip.
	return createFlatteningTestJob("http://flattener.invalid", lookupPath, crtdlPath), jobDir
}

// TestFlatteningStep_UsesFakeFlattener drives the flattening step through a fake
// Flattener and asserts the step's orchestration: the CRTDL group is compiled
// into a ViewDefinition, the provenance-linked resource is routed and batched to
// the flattener, and the flattener's rows are written to disk as CSV. The fake
// stands in for the HTTP flattener service.
func TestFlatteningStep_UsesFakeFlattener(t *testing.T) {
	var (
		gotViewDef models.ViewDefinition
		gotCount   int
	)
	fake := &servicestest.MockFlattener{
		FlattenFunc: func(vd models.ViewDefinition, resources []json.RawMessage) ([][]string, error) {
			gotViewDef = vd
			gotCount = len(resources)
			return [][]string{{"flattened-patient"}}, nil
		},
	}
	job, jobDir := newFlatteningStepFixture(t, fake)

	require.NoError(t, runPipelineStep(models.StepFlattening, job, jobDir, createFlatteningTestLogger()))

	// The provenance-linked Patient was routed to the fake, carrying a
	// ViewDefinition compiled from the CRTDL group.
	assert.Equal(t, 1, fake.Calls)
	assert.Equal(t, 1, gotCount)
	assert.Equal(t, "Patient", gotViewDef.Resource, "flattener must receive a ViewDefinition compiled from the CRTDL group + lookup")

	// The fake's CSV output landed in the step's csv/ directory.
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	require.Len(t, csvFiles, 1)
	content, err := os.ReadFile(csvFiles[0])
	require.NoError(t, err)
	assert.Contains(t, string(content), "flattened-patient")
}

// The step checks the flattener before it sends any request, so a stopped
// flattener fails the step at once.
func TestFlatteningStep_FailsWhenFlattenerHealthCheckFails(t *testing.T) {
	fake := &servicestest.MockFlattener{HealthCheckErr: errors.New("flattener does not answer")}
	job, jobDir := newFlatteningStepFixture(t, fake)

	err := runPipelineStep(models.StepFlattening, job, jobDir, createFlatteningTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "flattener does not answer")
	assert.Equal(t, 0, fake.Calls)
	assert.Equal(t, 1, fake.HealthCheckCalls)
}

// The health check runs before the step scans the input, because the scan can
// take long. An empty input directory would fail the scan, so the health check
// error shows which check ran first.
func TestFlatteningStep_ChecksFlattenerBeforeScanningInput(t *testing.T) {
	fake := &servicestest.MockFlattener{HealthCheckErr: errors.New("flattener does not answer")}
	job, jobDir := newFlatteningStepFixture(t, fake)
	require.NoError(t, os.Remove(filepath.Join(jobDir, "import", "patients.ndjson")))

	err := runPipelineStep(models.StepFlattening, job, jobDir, createFlatteningTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Equal(t, 0, fake.Calls)
}

// The zero value of MockFlattener must be usable: a step under test that only
// needs the call count gets no rows and no error.
func TestMockFlattener_WithoutFlattenFuncReturnsNoRows(t *testing.T) {
	mock := &servicestest.MockFlattener{}

	rows, err := mock.Flatten(
		models.ViewDefinition{Name: "patients", Resource: "Patient"},
		[]json.RawMessage{json.RawMessage(`{"resourceType":"Patient","id":"1"}`)},
	)

	require.NoError(t, err)
	assert.Nil(t, rows)
	assert.Equal(t, 1, mock.Calls)
}

// A validation service that answers with a JSON null body yields a result with
// no OperationOutcome. Such a chunk contributes no line to the report.
func TestValidationStep_ChunkWithoutOutcomeIsSkippedInReport(t *testing.T) {
	mock := &servicestest.MockResourceValidator{
		ValidateFunc: func(map[string]any) (*services.ValidationResult, error) {
			return &services.ValidationResult{OperationOutcome: nil}, nil
		},
	}
	pipeline.SetResourceValidatorFactoryForTesting(func(_ string, _ *services.HTTPClient, _ *lib.Logger) services.ResourceValidator {
		return mock
	})
	defer pipeline.ResetResourceValidatorFactory()

	tmpDir := t.TempDir()
	job := createValidationTestJob("http://unused-by-fake")
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeValidationNDJSON(t, filepath.Join(importDir, "Patient.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	require.NoError(t, runPipelineStep(models.StepValidation, job, tmpDir, createValidationTestLogger()))

	reportFile := filepath.Join(tmpDir, "validation", "Patient.validation.ndjson")
	content, err := os.ReadFile(reportFile)
	require.NoError(t, err)
	assert.Empty(t, content, "a chunk without an OperationOutcome writes no report line")
}

// An OperationOutcome that JSON cannot encode fails the step, and the report
// file stays absent: the atomic write publishes nothing.
func TestValidationStep_UnencodableOutcomeFailsStepAndWritesNoReport(t *testing.T) {
	mock := &servicestest.MockResourceValidator{
		ValidateFunc: func(map[string]any) (*services.ValidationResult, error) {
			return &services.ValidationResult{OperationOutcome: map[string]any{
				"resourceType": "OperationOutcome",
				"issue":        make(chan int),
			}}, nil
		},
	}
	pipeline.SetResourceValidatorFactoryForTesting(func(_ string, _ *services.HTTPClient, _ *lib.Logger) services.ResourceValidator {
		return mock
	})
	defer pipeline.ResetResourceValidatorFactory()

	tmpDir := t.TempDir()
	job := createValidationTestJob("http://unused-by-fake")
	importDir := filepath.Join(tmpDir, "import")
	require.NoError(t, os.MkdirAll(importDir, 0755))
	writeValidationNDJSON(t, filepath.Join(importDir, "Patient.ndjson"), []map[string]any{
		{"resourceType": "Patient", "id": "p1"},
	})

	err := runPipelineStep(models.StepValidation, job, tmpDir, createValidationTestLogger())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to marshal OperationOutcome")

	assert.NoFileExists(t, filepath.Join(tmpDir, "validation", "Patient.validation.ndjson"))
}
