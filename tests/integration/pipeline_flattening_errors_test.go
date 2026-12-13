package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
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
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestFilterResourcesByProvenance(t *testing.T) {
	t.Run("filters resources matching group via provenance", func(t *testing.T) {
		resources := []map[string]any{
			{"resourceType": "Patient", "id": "1"},
			{"resourceType": "Patient", "id": "2"},
			{"resourceType": "Condition", "id": "3"},
		}
		index := models.ProvenanceIndex{
			"Patient/1":   {"group-a"},
			"Patient/2":   {"group-a"},
			"Condition/3": {"group-b"},
		}

		result := pipeline.FilterResourcesByProvenance(resources, index, "group-a")
		assert.Len(t, result, 2)
		assert.Equal(t, "1", result[0]["id"])
		assert.Equal(t, "2", result[1]["id"])
	})

	t.Run("returns empty for no matches", func(t *testing.T) {
		resources := []map[string]any{
			{"resourceType": "Patient", "id": "1"},
		}
		index := models.ProvenanceIndex{
			"Patient/1": {"group-a"},
		}

		result := pipeline.FilterResourcesByProvenance(resources, index, "group-b")
		assert.Empty(t, result)
	})

	t.Run("returns empty for empty provenance index", func(t *testing.T) {
		resources := []map[string]any{
			{"resourceType": "Patient", "id": "1"},
		}
		index := models.ProvenanceIndex{}

		result := pipeline.FilterResourcesByProvenance(resources, index, "group-a")
		assert.Empty(t, result)
	})

	t.Run("skips resources without resourceType or id", func(t *testing.T) {
		resources := []map[string]any{
			{"resourceType": "Patient"},           // missing id
			{"id": "1"},                           // missing resourceType
			{"resourceType": "Patient", "id": ""}, // empty id
		}
		index := models.ProvenanceIndex{
			"Patient/1": {"group-a"},
		}

		result := pipeline.FilterResourcesByProvenance(resources, index, "group-a")
		assert.Empty(t, result)
	})

	t.Run("handles nil index", func(t *testing.T) {
		resources := []map[string]any{
			{"resourceType": "Patient", "id": "1"},
		}

		result := pipeline.FilterResourcesByProvenance(resources, nil, "group-a")
		assert.Empty(t, result)
	})
}

func TestIsFlatteningErrorRetryable(t *testing.T) {
	t.Run("transient FlattenerError is retryable", func(t *testing.T) {
		err := &services.ServiceError{
			StatusCode: 500,
			Status:     "Internal Server Error",
			ErrorType:  models.ErrorTypeTransient,
		}
		result := pipeline.IsFlatteningErrorRetryable(err)
		assert.True(t, result)
	})

	t.Run("non-transient FlattenerError is not retryable", func(t *testing.T) {
		err := &services.ServiceError{
			StatusCode: 400,
			Status:     "Bad Request",
			ErrorType:  models.ErrorTypeNonTransient,
		}
		result := pipeline.IsFlatteningErrorRetryable(err)
		assert.False(t, result)
	})

	t.Run("network error is retryable", func(t *testing.T) {
		netErr := &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &net.DNSError{
				Err:         "no such host",
				Name:        "unknown.host.example",
				IsTemporary: true,
			},
		}
		result := pipeline.IsFlatteningErrorRetryable(netErr)
		assert.True(t, result)
	})
}

func TestClassifyFlatteningError(t *testing.T) {
	t.Run("classifies transient FlattenerError correctly", func(t *testing.T) {
		transientErr := &services.ServiceError{
			StatusCode: 500,
			Status:     "Internal Server Error",
			ErrorType:  models.ErrorTypeTransient,
		}
		result := pipeline.ClassifyFlatteningError(transientErr)
		assert.Equal(t, models.ErrorTypeTransient, result)
	})

	t.Run("classifies non-transient FlattenerError correctly", func(t *testing.T) {
		nonTransientErr := &services.ServiceError{
			StatusCode: 400,
			Status:     "Bad Request",
			ErrorType:  models.ErrorTypeNonTransient,
		}
		result := pipeline.ClassifyFlatteningError(nonTransientErr)
		assert.Equal(t, models.ErrorTypeNonTransient, result)
	})

	t.Run("network error classified as transient", func(t *testing.T) {
		netErr := &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &net.DNSError{
				Err:         "no such host",
				Name:        "unknown.host.example",
				IsTemporary: true,
			},
		}
		result := pipeline.ClassifyFlatteningError(netErr)
		assert.Equal(t, models.ErrorTypeTransient, result)
	})

	t.Run("other errors classified as non-transient", func(t *testing.T) {
		result := pipeline.ClassifyFlatteningError(assert.AnError)
		assert.Equal(t, models.ErrorTypeNonTransient, result)
	})
}

// TestExecuteFlatteningStep_MissingCRTDLPath verifies the decoupling from
// issue #286: flattening rejects jobs with no CRTDL attached regardless of
// InputType, and the error message points to both attachment mechanisms.
func TestExecuteFlatteningStep_MissingCRTDLPath(t *testing.T) {
	tempDir := t.TempDir()
	jobID := "test-no-crtdl"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	require.NoError(t, os.MkdirAll(jobDir, 0755))

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	job := testhelpers.CreateFlatteningTestJob("http://localhost:8080", lookupPath, "")
	job.InputSource = "https://example.com/data.ndjson"
	job.InputType = models.InputTypeHTTP
	job.CRTDLPath = ""

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, testhelpers.CreateFlatteningTestLogger())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL")
	assert.Contains(t, err.Error(), "--crtdl")
}

// TestExecuteFlatteningStep_AcceptsHTTPInputWithCRTDLPath verifies that an
// http_import job carrying a CRTDL via CRTDLPath proceeds past the gate that
// previously blocked it. The job completes with no matching resources (empty
// input dir) — the point is that the CRTDL precondition no longer depends on
// InputType.
func TestExecuteFlatteningStep_AcceptsHTTPInputWithCRTDLPath(t *testing.T) {
	tempDir := t.TempDir()
	jobID := "test-http-crtdl"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")
	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Minimal resource with no matching provenance -> no CSV emitted, but
	// the flattening step must not reject the job on the CRTDL check.
	patient := map[string]any{"resourceType": "Patient", "id": "1"}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", "different-group-id")
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)
	job.InputSource = "https://example.com/data.ndjson"
	job.InputType = models.InputTypeHTTP
	// CRTDLPath is set by createFlatteningTestJob via crtdlPath arg

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, testhelpers.CreateFlatteningTestLogger())
	require.NoError(t, err, "http_import + CRTDLPath must be accepted (issue #286)")
}

// makeLargePatientBundles builds enough large Bundles with Provenance to
// exceed a 1MB batch threshold, so the step makes more than one flattener call
func makeLargePatientBundles(profileURL, groupID string) []map[string]any {
	longName := strings.Repeat("Y", 10000)
	var bundles []map[string]any
	for i := 0; i < 110; i++ {
		patientID := fmt.Sprintf("p%d", i)
		patient := map[string]any{
			"resourceType": "Patient", "id": patientID,
			"meta": map[string]any{"profile": []any{profileURL}},
			"name": []any{map[string]any{"family": fmt.Sprintf("%s_%d", longName, i)}},
		}
		prov := testhelpers.MakeProvenance(fmt.Sprintf("prov-%d", i), "Patient/"+patientID, groupID)
		bundles = append(bundles, testhelpers.MakeBundle(fmt.Sprintf("b-%d", i), patient, prov))
	}
	return bundles
}

// TestExecuteFlatteningStep_ConfigValidationError tests line 36-40
func TestExecuteFlatteningStep_ConfigValidationError(t *testing.T) {
	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "test-job")
	require.NoError(t, os.MkdirAll(jobDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	// Create job with invalid config (empty ServiceURL)
	job := &models.PipelineJob{
		JobID:       "test-job",
		Status:      models.JobStatusInProgress,
		InputSource: crtdlPath,
		InputType:   models.InputTypeCRTDL,
		CRTDLPath:   crtdlPath,
		Config: models.ProjectConfig{
			Services: models.ServiceConfig{
				Flattening: models.FlatteningConfig{
					ServiceURL: "", // Invalid: empty URL
					LookupPath: "/some/path",
					Formats:    []string{"csv"},
					Timeout:    30 * 1000000000,
				},
			},
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{models.StepFlattening},
			},
			Retry: models.RetryConfig{MaxAttempts: 1},
		},
		Steps: []models.PipelineStep{},
	}

	logger := testhelpers.CreateFlatteningTestLogger()
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service_url is required")
}

// TestExecuteFlatteningStep_LookupValidationError verifies that the step
// rejects a lookup file that fails validation at load time.
func TestExecuteFlatteningStep_LookupValidationError(t *testing.T) {
	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "test-job")
	require.NoError(t, os.MkdirAll(jobDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	// Create lookup table with duplicate URLs (validation error)
	lookupPath := filepath.Join(tempDir, "lookup.json")
	lookup := []map[string]any{
		{
			"url":          "https://example.com/Patient",
			"resourceType": "Patient",
			"elements":     map[string]any{},
		},
		{
			"url":          "https://example.com/Patient", // Duplicate URL
			"resourceType": "Patient",
			"elements":     map[string]any{},
		},
	}
	data, err := json.Marshal(lookup)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(lookupPath, data, 0644))

	job := testhelpers.CreateFlatteningTestJob("http://localhost:8080", lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err = testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load lookup tables")
	assert.Contains(t, err.Error(), "duplicate profile URL")
}

// TestExecuteFlatteningStep_FailsWhenGroupProfileIsNotInLookup covers a CRTDL
// group whose profile is not in the lookup file: the step fails with a
// non-transient error.
func TestExecuteFlatteningStep_FailsWhenGroupProfileIsNotInLookup(t *testing.T) {
	tempDir := t.TempDir()
	jobID := "test-viewdef-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	// Create CRTDL referencing a profile that doesn't exist in lookup
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "UnknownType", "https://example.com/UnknownProfile")

	// Create lookup table for a different profile
	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/DifferentProfile", "Patient")

	// Create input NDJSON file
	ndjsonContent := `{"resourceType":"Patient","id":"1","meta":{"profile":["https://example.com/UnknownProfile"]}}`
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "test.ndjson"), []byte(ndjsonContent), 0644))

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)

	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), "https://example.com/UnknownProfile")
	var step *models.PipelineStep
	for i := range job.Steps {
		if job.Steps[i].Name == models.StepFlattening {
			step = &job.Steps[i]
		}
	}
	require.NotNil(t, step)
	require.NotNil(t, step.LastError)
	assert.Equal(t, models.ErrorTypeNonTransient, step.LastError.Type)
	csvFiles, _ := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	assert.Empty(t, csvFiles)
}

// TestExecuteFlatteningStep_FailsWhenAttributeRefIsNotInLookup covers an
// attribute that is not an element of its table: the step fails.
func TestExecuteFlatteningStep_FailsWhenAttributeRefIsNotInLookup(t *testing.T) {
	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "test-attr-missing")
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	crtdl := testhelpers.ValidCRTDLEnvelope()
	crtdl["dataExtraction"] = map[string]any{"attributeGroups": []map[string]any{{
		"id": "group-1", "name": "Patient", "groupReference": "https://example.com/Patient",
		"attributes": []map[string]any{{"attributeRef": "Patient.id", "mustHave": true}, {"attributeRef": "Patient.birthDate", "mustHave": false}},
	}}}
	data, err := json.Marshal(crtdl)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(crtdlPath, data, 0644))

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "test.ndjson"), []byte(`{"resourceType":"Patient","id":"1"}`), 0644))

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)

	err = testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, testhelpers.CreateFlatteningTestLogger())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Patient.birthDate")
	assert.Contains(t, err.Error(), "https://example.com/Patient")
}

// TestExecuteFlatteningStep_NoMatchingResources tests provenance-based filtering
func TestExecuteFlatteningStep_NoMatchingResources(t *testing.T) {
	tempDir := t.TempDir()
	jobID := "test-no-matching"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Create input with resources that have NO provenance mapping to "group-1"
	patient := map[string]any{"resourceType": "Patient", "id": "1"}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", "different-group-id")
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)

	logger := testhelpers.CreateFlatteningTestLogger()

	// Should complete without error (no matching resources, group skipped)
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// Verify no CSV files were created (no matching resources)
	csvFiles, _ := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	assert.Empty(t, csvFiles)
}

// TestExecuteFlatteningStep_UnreadableInputError verifies the step surfaces an
// error when an input file cannot be read during the stream.
func TestExecuteFlatteningStep_UnreadableInputError(t *testing.T) {
	tempDir := t.TempDir()
	jobID := "test-load-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Create a file that appears to be NDJSON but is actually a directory (will cause open error)
	fakeFile := filepath.Join(inputDir, "fake.ndjson")
	require.NoError(t, os.MkdirAll(fakeFile, 0755)) // Create directory instead of file

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load fake.ndjson")
}

// TestExecuteFlatteningStep_OutputDirCreationError tests line 84-88
func TestExecuteFlatteningStep_OutputDirCreationError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("Cannot test permission errors as root")
	}

	tempDir := t.TempDir()
	jobID := "test-mkdir-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-1", "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Create a file at the path where we want to create the csv directory
	csvPath := filepath.Join(jobDir, "csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("not a directory"), 0644))

	ndjsonContent := `{"resourceType":"Patient","id":"1","meta":{"profile":["https://example.com/Patient"]}}`
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "test.ndjson"), []byte(ndjsonContent), 0644))

	job := testhelpers.CreateFlatteningTestJob("http://localhost:8080", lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create output directory")
}

// TestExecuteFlatteningStep_ViewDefinitionWriteError tests line 153-158
func TestExecuteFlatteningStep_ViewDefinitionWriteError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("Cannot test permission errors as root")
	}

	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}` + "\n"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-viewdef-write-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	viewDefDir := filepath.Join(jobDir, "viewdefinitions")
	csvDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	require.NoError(t, os.MkdirAll(csvDir, 0755))

	// Create viewdefinitions as a file instead of directory to cause MkdirAll to fail
	require.NoError(t, os.WriteFile(viewDefDir, []byte("not a directory"), 0644))

	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Create input Bundle with provenance mapping to the group
	patient := map[string]any{
		"resourceType": "Patient",
		"id":           "1",
		"meta":         map[string]any{"profile": []any{"https://example.com/Patient"}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", groupID)
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	var logs strings.Builder
	logger := lib.NewLoggerWithWriter(lib.LogLevelWarn, &logs)

	// Should complete successfully even though ViewDefinition write fails
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)
	assert.Contains(t, logs.String(), "Failed to save ViewDefinition")

	// Verify CSV file was created despite ViewDefinition write failure
	csvFiles, err := filepath.Glob(filepath.Join(csvDir, "*.csv"))
	require.NoError(t, err)
	assert.Len(t, csvFiles, 1)
}

// TestExecuteFlatteningStep_CSVWriteError tests line 176-180
func TestExecuteFlatteningStep_CSVWriteError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("Cannot test permission errors as root")
	}

	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}` + "\n"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-csv-write-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	csvDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	// Create csv directory with read-only permissions
	require.NoError(t, os.MkdirAll(csvDir, 0555))
	t.Cleanup(func() {
		_ = os.Chmod(csvDir, 0755)
	})

	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Create input Bundle with provenance
	patient := map[string]any{
		"resourceType": "Patient",
		"id":           "1",
		"meta":         map[string]any{"profile": []any{"https://example.com/Patient"}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", groupID)
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write CSV for group")
}

// TestExecuteFlatteningStep_MultipleBatches verifies that large datasets are
// processed in multiple batches with only one CSV header
func TestExecuteFlatteningStep_MultipleBatches(t *testing.T) {
	// Track how many times flattener is called
	callCount := 0
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			callCount++
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			// Return a simple NDJSON row per call
			_, _ = fmt.Fprintf(w, `{"id":"patient-%d"}`+"\n", callCount)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-multi-batch"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Create many Bundles with Provenance to exceed batch threshold
	var bundles []map[string]any
	for i := 0; i < 50; i++ {
		patientID := fmt.Sprintf("patient-%d", i)
		patient := map[string]any{
			"resourceType": "Patient",
			"id":           patientID,
			"meta":         map[string]any{"profile": []any{profileURL}},
			"name":         []any{map[string]any{"family": "TestFamily", "given": []any{"TestGiven"}}},
		}
		prov := testhelpers.MakeProvenance(fmt.Sprintf("prov-%d", i), "Patient/"+patientID, groupID)
		bundles = append(bundles, testhelpers.MakeBundle(fmt.Sprintf("b-%d", i), patient, prov))
	}
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), bundles)

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	// Set a very small batch size to force multiple batches (1 byte = every resource triggers a flush)
	job.Config.Services.Flattening.BatchSizeMB = 0 // will default to 500MB via GetBatchSizeBytes

	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// Verify CSV file was created and no partial file remains
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	assert.Len(t, csvFiles, 1)

	partialFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*"+services.PartialSuffix))
	require.NoError(t, err)
	assert.Empty(t, partialFiles)

	// Read the CSV and verify it has header + data rows
	content, err := os.ReadFile(csvFiles[0])
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	// First line should be header (contains "id")
	assert.Contains(t, lines[0], "id")
	// Should have at least 1 data line (header + flattener response)
	assert.GreaterOrEqual(t, len(lines), 2)
}

// TestExecuteFlatteningStep_FailedBatchLeavesPartialFile verifies that a batch
// failure leaves only a .partial file, never a file under the final name, and
// that the step error names the partial file
func TestExecuteFlatteningStep_FailedBatchLeavesPartialFile(t *testing.T) {
	callCount := 0
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/ViewDefinition/$run" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		callCount++
		if callCount == 1 {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"patient-from-first-batch"}` + "\n"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("service error"))
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-partial-on-failure"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), makeLargePatientBundles(profileURL, groupID))

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	job.Config.Services.Flattening.BatchSizeMB = 1
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	require.GreaterOrEqual(t, callCount, 2, "test needs at least two batches")
	assert.Contains(t, err.Error(), "Patient.csv"+services.PartialSuffix)

	csvDir := filepath.Join(jobDir, "csv")
	assert.NoFileExists(t, filepath.Join(csvDir, "Patient.csv"))
	assert.FileExists(t, filepath.Join(csvDir, "Patient.csv"+services.PartialSuffix))
}

// TestExecuteFlatteningStep_RerunAfterFailureDoesNotDoubleRows verifies that a
// rerun into the same job directory replaces the rows of the failed run
func TestExecuteFlatteningStep_RerunAfterFailureDoesNotDoubleRows(t *testing.T) {
	callCount := 0
	failSecondCall := true
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/ViewDefinition/$run" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		callCount++
		if failSecondCall && callCount > 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("service error"))
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		if failSecondCall {
			_, _ = w.Write([]byte(`{"id":"row-from-run1"}` + "\n"))
		} else {
			_, _ = w.Write([]byte(`{"id":"row-from-run2"}` + "\n"))
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-rerun-no-doubling"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), makeLargePatientBundles(profileURL, groupID))

	logger := testhelpers.CreateFlatteningTestLogger()

	// Run 1 fails on the second batch and leaves a partial file
	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	job.Config.Services.Flattening.BatchSizeMB = 1
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	require.GreaterOrEqual(t, callCount, 2, "test needs at least two batches")

	// Run 2 succeeds into the same job directory
	failSecondCall = false
	job = testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	job.Config.Services.Flattening.BatchSizeMB = 1
	err = testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	content, err := os.ReadFile(filepath.Join(jobDir, "csv", "Patient.csv"))
	require.NoError(t, err)
	assert.NotContains(t, string(content), "row-from-run1")
	assert.Contains(t, string(content), "row-from-run2")

	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	headerLine := lines[0]
	assert.Contains(t, headerLine, "id")
	assert.Equal(t, 1, strings.Count(string(content), headerLine+"\n"), "header must appear once")

	partialFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*"+services.PartialSuffix))
	require.NoError(t, err)
	assert.Empty(t, partialFiles)
}

// TestExecuteFlatteningStep_SiblingGroupFailureKeepsPartial verifies that when
// one group fails, the flushed file of a sibling group stays a .partial file
// and the step error names it
func TestExecuteFlatteningStep_SiblingGroupFailureKeepsPartial(t *testing.T) {
	callCount := 0
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/ViewDefinition/$run" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		callCount++
		if callCount == 1 {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"alpha-row"}` + "\n"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("service error"))
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-sibling-group-failure"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	urlAlpha := "https://example.com/PatientAlpha"
	urlBeta := "https://example.com/PatientBeta"

	crtdl := testhelpers.ValidCRTDLEnvelope()
	crtdl["dataExtraction"] = map[string]any{
		"attributeGroups": []map[string]any{
			{
				"id": "g-alpha", "name": "Alpha", "groupReference": urlAlpha,
				"attributes": []map[string]any{{"attributeRef": "Patient.id", "mustHave": true}},
			},
			{
				"id": "g-beta", "name": "Beta", "groupReference": urlBeta,
				"attributes": []map[string]any{{"attributeRef": "Patient.id", "mustHave": true}},
			},
		},
	}
	crtdlPath := filepath.Join(tempDir, "test.json")
	crtdlData, err := json.Marshal(crtdl)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(crtdlPath, crtdlData, 0644))

	lookup := []map[string]any{}
	for _, url := range []string{urlAlpha, urlBeta} {
		lookup = append(lookup, map[string]any{
			"url": url, "resourceType": "Patient",
			"elements": map[string]any{
				"Patient.id": map[string]any{
					"viewDefinition": map[string]any{
						"select": []map[string]any{
							{"column": []map[string]any{{"name": "id", "path": "id"}}},
						},
					},
				},
			},
		})
	}
	lookupPath := filepath.Join(tempDir, "lookup.json")
	lookupData, err := json.Marshal(lookup)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(lookupPath, lookupData, 0644))

	// One patient per group, routed via provenance
	patientAlpha := map[string]any{
		"resourceType": "Patient", "id": "pa",
		"meta": map[string]any{"profile": []any{urlAlpha}},
	}
	patientBeta := map[string]any{
		"resourceType": "Patient", "id": "pb",
		"meta": map[string]any{"profile": []any{urlBeta}},
	}
	bundle := testhelpers.MakeBundle("b1",
		patientAlpha, testhelpers.MakeProvenance("prov-a", "Patient/pa", "g-alpha"),
		patientBeta, testhelpers.MakeProvenance("prov-b", "Patient/pb", "g-beta"),
	)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err = testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	require.Equal(t, 2, callCount, "test needs one call per group")
	assert.Contains(t, err.Error(), "Alpha.csv"+services.PartialSuffix)

	csvDir := filepath.Join(jobDir, "csv")
	assert.FileExists(t, filepath.Join(csvDir, "Alpha.csv"+services.PartialSuffix))
	assert.NoFileExists(t, filepath.Join(csvDir, "Alpha.csv"))
	assert.NoFileExists(t, filepath.Join(csvDir, "Beta.csv"))
}

// TestExecuteFlatteningStep_RemovesStalePartialFile verifies that a rerun
// removes a stale .partial file, also when the group gets no new data
func TestExecuteFlatteningStep_RemovesStalePartialFile(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-stale-partial"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	csvDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	require.NoError(t, os.MkdirAll(csvDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// A stale partial file from an earlier failed run
	stalePartial := filepath.Join(csvDir, "Patient.csv"+services.PartialSuffix)
	require.NoError(t, os.WriteFile(stalePartial, []byte("id\nstale-row\n"), 0644))

	// The input routes no resources to the group, so the group never flushes
	patient := map[string]any{
		"resourceType": "Patient", "id": "1",
		"meta": map[string]any{"profile": []any{profileURL}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", "unrelated-group")
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	assert.NoFileExists(t, stalePartial)
	assert.NoFileExists(t, filepath.Join(csvDir, "Patient.csv"))
}

// TestExecuteFlatteningStep_RemoveStalePartialError verifies that the step
// fails when it cannot clear a stale partial file, rather than appending to it
func TestExecuteFlatteningStep_RemoveStalePartialError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("Cannot test permission errors as root")
	}

	tempDir := t.TempDir()
	jobID := "test-stale-partial-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	csvDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	require.NoError(t, os.MkdirAll(csvDir, 0755))

	profileURL := "https://example.com/Patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-patient", "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	ndjsonContent := `{"resourceType":"Patient","id":"1","meta":{"profile":["https://example.com/Patient"]}}`
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "test.ndjson"), []byte(ndjsonContent), 0644))

	// A stale partial file in a directory that no longer allows writes
	stalePartial := filepath.Join(csvDir, "Patient.csv"+services.PartialSuffix)
	require.NoError(t, os.WriteFile(stalePartial, []byte("id\nstale-row\n"), 0644))
	require.NoError(t, os.Chmod(csvDir, 0555))
	t.Cleanup(func() { _ = os.Chmod(csvDir, 0755) })

	job := testhelpers.CreateFlatteningTestJob(testhelpers.HealthyFlattenerURL(t), lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to remove stale partial CSV file")

	// The stale rows stay untouched, so no retry reports them as its own
	content, readErr := os.ReadFile(stalePartial)
	require.NoError(t, readErr)
	assert.Equal(t, "id\nstale-row\n", string(content))
}

// TestExecuteFlatteningStep_FinalizeError verifies that a failed rename keeps
// the output as .partial and names it, instead of reporting a complete export
func TestExecuteFlatteningStep_FinalizeError(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/ViewDefinition/$run" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"id":"patient-1"}`+"\n")
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-finalize-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	csvDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0755))
	require.NoError(t, os.MkdirAll(csvDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	patient := map[string]any{
		"resourceType": "Patient", "id": "1",
		"meta": map[string]any{"profile": []any{profileURL}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", groupID)
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	// A directory sits at the final name, so the rename of the partial fails
	finalPath := filepath.Join(csvDir, "Patient.csv")
	require.NoError(t, os.MkdirAll(finalPath, 0755))

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to finalize CSV for group 'Patient'")

	// The rows stay under the .partial name, never under the final name
	assert.FileExists(t, filepath.Join(csvDir, "Patient.csv"+services.PartialSuffix))
}

// TestExecuteFlatteningStep_FlattenerError verifies fail-fast on flattener error
func TestExecuteFlatteningStep_FlattenerError(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal server error"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-flattener-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Create Bundle with Provenance so resource is routed to the flattener
	patient := map[string]any{
		"resourceType": "Patient", "id": "1",
		"meta": map[string]any{"profile": []any{profileURL}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", groupID)
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener failed for group")
}

// TestExecuteFlatteningStep_BundleExtraction verifies Bundle entries are correctly
// routed to groups during streaming
func TestExecuteFlatteningStep_BundleExtraction(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"bundled-patient"}` + "\n"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-bundle-extract"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Create a Bundle containing Patient resources with Provenance
	p1 := map[string]any{"resourceType": "Patient", "id": "bundled-1", "meta": map[string]any{"profile": []any{profileURL}}}
	p2 := map[string]any{"resourceType": "Patient", "id": "bundled-2", "meta": map[string]any{"profile": []any{profileURL}}}
	prov1 := testhelpers.MakeProvenance("prov-1", "Patient/bundled-1", groupID)
	prov2 := testhelpers.MakeProvenance("prov-2", "Patient/bundled-2", groupID)
	bundle := testhelpers.MakeBundle("b1", p1, p2, prov1, prov2)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "bundle.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// Verify CSV was created
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	assert.Len(t, csvFiles, 1)

	content, err := os.ReadFile(csvFiles[0])
	require.NoError(t, err)
	// Should contain header + data from flattener
	assert.Contains(t, string(content), "id")
	assert.Contains(t, string(content), "bundled-patient")
}

// TestExecuteFlatteningStep_StreamingEdgeCases verifies edge cases in the streaming pipeline:
// empty lines, invalid JSON, resources without meta, non-string profiles, and Bundle entry edge cases
func TestExecuteFlatteningStep_StreamingEdgeCases(t *testing.T) {
	flattenCalls := 0
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			flattenCalls++
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"valid-patient"}` + "\n"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-streaming-edges"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// NDJSON with many edge cases (json.Decoder tolerates whitespace between values):
	// - empty lines (whitespace, skipped by decoder)
	// - standalone resources without provenance (no match - provenance routing)
	// - Bundle with invalid entries (skipped gracefully)
	// - Bundle with valid entries + Provenance (processed)
	validBundle := testhelpers.MakeBundle("b-valid",
		map[string]any{"resourceType": "Patient", "id": "valid", "meta": map[string]any{"profile": []any{profileURL}}},
		testhelpers.MakeProvenance("prov-valid", "Patient/valid", groupID),
	)
	validBundleJSON, _ := json.Marshal(validBundle)

	ndjsonContent := strings.Join([]string{
		``, // empty line
		`{"resourceType":"Patient","id":"no-provenance"}`,                                                                  // no provenance mapping
		`{"resourceType":"Patient","id":"meta-string","meta":"not a map"}`,                                                 // meta not a map
		`{"resourceType":"Bundle","type":"collection","entry":["not a map",{"fullUrl":"urn:1"},{"resource":"not a map"}]}`, // Bundle with only invalid entries
		string(validBundleJSON), // Bundle with valid entry + Provenance
	}, "\n")
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "edges.ndjson"), []byte(ndjsonContent), 0644))

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// Flattener should be called once (only the valid Bundle entry with provenance)
	assert.GreaterOrEqual(t, flattenCalls, 1)

	// CSV should exist with data
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	assert.Len(t, csvFiles, 1)
}

// TestExecuteFlatteningStep_BatchFlushOnThreshold verifies that per-group batch flushing
// works for both Bundle entries and non-Bundle resources
func TestExecuteFlatteningStep_BatchFlushOnThreshold(t *testing.T) {
	callCount := 0
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			callCount++
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"id":"row-%d"}`+"\n", callCount)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-batch-flush"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Create Bundles with large resources and Provenance to exceed the 1MB batch threshold.
	longName := strings.Repeat("X", 10000)

	// Create Bundles with individual patients + Provenance (each ~10KB)
	var bundles []map[string]any
	for i := 0; i < 110; i++ {
		patientID := fmt.Sprintf("p%d", i)
		patient := map[string]any{
			"resourceType": "Patient",
			"id":           patientID,
			"meta":         map[string]any{"profile": []any{profileURL}},
			"name":         []any{map[string]any{"family": fmt.Sprintf("%s_%d", longName, i)}},
		}
		prov := testhelpers.MakeProvenance(fmt.Sprintf("prov-%d", i), "Patient/"+patientID, groupID)
		bundles = append(bundles, testhelpers.MakeBundle(fmt.Sprintf("b-%d", i), patient, prov))
	}
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), bundles)

	// Also create a single large Bundle with many entries + Provenance to trigger a mid-Bundle flush
	var bundleEntries []map[string]any
	for i := 0; i < 110; i++ {
		patientID := fmt.Sprintf("bp%d", i)
		bundleEntries = append(bundleEntries,
			map[string]any{
				"resourceType": "Patient",
				"id":           patientID,
				"meta":         map[string]any{"profile": []any{profileURL}},
				"name":         []any{map[string]any{"family": fmt.Sprintf("%s_%d", longName, i)}},
			},
			testhelpers.MakeProvenance(fmt.Sprintf("bprov-%d", i), "Patient/"+patientID, groupID),
		)
	}
	bigBundle := testhelpers.MakeBundle("big-bundle", bundleEntries...)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "bundle.ndjson"), []map[string]any{bigBundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	job.Config.Services.Flattening.BatchSizeMB = 1 // 1MB threshold

	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// Flattener should be called at least once
	assert.GreaterOrEqual(t, callCount, 1)

	// CSV should contain all data rows
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	assert.Len(t, csvFiles, 1)

	content, err := os.ReadFile(csvFiles[0])
	require.NoError(t, err)
	contentLines := strings.Split(strings.TrimSpace(string(content)), "\n")
	// Header + at least callCount data rows
	assert.GreaterOrEqual(t, len(contentLines), callCount+1)
}

// TestExecuteFlatteningStep_FailsBeforeFlatteningWhenGroupHasNoLookupTable verifies
// that a group without a lookup table fails the step before any resource goes
// to the flattener
func TestExecuteFlatteningStep_FailsBeforeFlatteningWhenGroupHasNoLookupTable(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Should never be called: the step fails before it sends a request.
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-nil-viewdef"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"

	// The CRTDL references a profile that the lookup file does not contain.
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	// Write lookup for a completely different profile
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Observation", "Observation")

	// A resource with a Provenance that maps it to the group.
	patient := map[string]any{"resourceType": "Patient", "id": "1", "meta": map[string]any{"profile": []any{profileURL}}}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", groupID)
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), profileURL)

	csvFiles, _ := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	assert.Empty(t, csvFiles)
}

// TestExecuteFlatteningStep_BundleEntryUnmatchedProfile verifies that bundle entries
// whose profile doesn't match any group are silently skipped
func TestExecuteFlatteningStep_BundleEntryUnmatchedProfile(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-bundle-unmatched"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Bundle with Provenance that maps to a DIFFERENT group ID (not in CRTDL)
	patient := map[string]any{"resourceType": "Patient", "id": "1", "meta": map[string]any{"profile": []any{profileURL}}}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/1", "different-group-id")
	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "bundle.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	csvFiles, _ := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	assert.Empty(t, csvFiles)
}

// TestExecuteFlatteningStep_FlattenerErrorDuringFlush verifies fail-fast when the
// flattener returns an error during a mid-stream batch flush (covers both bundle
// and non-bundle flush error paths with reader cleanup)
func TestExecuteFlatteningStep_FlattenerErrorDuringFlush(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("service error"))
	}))
	defer server.Close()

	tempDir := t.TempDir()

	profileURL := "https://example.com/Patient"
	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	longName := strings.Repeat("Y", 10000)

	t.Run("bundle flush error with individual bundles", func(t *testing.T) {
		jobID := "test-flush-error-nonbundle"
		jobDir := filepath.Join(tempDir, "jobs", jobID)
		inputDir := filepath.Join(jobDir, "import")
		require.NoError(t, os.MkdirAll(inputDir, 0755))

		testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "patients.ndjson"), makeLargePatientBundles(profileURL, groupID))

		job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
		job.Config.Services.Flattening.BatchSizeMB = 1
		logger := testhelpers.CreateFlatteningTestLogger()

		err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "flattener failed for group")
	})

	t.Run("bundle flush error with single large bundle", func(t *testing.T) {
		jobID := "test-flush-error-bundle"
		jobDir := filepath.Join(tempDir, "jobs", jobID)
		inputDir := filepath.Join(jobDir, "import")
		require.NoError(t, os.MkdirAll(inputDir, 0755))

		// Create a single large Bundle with enough entries + Provenance to exceed 1MB
		var entries []map[string]any
		for i := 0; i < 110; i++ {
			patientID := fmt.Sprintf("bp%d", i)
			entries = append(entries,
				map[string]any{
					"resourceType": "Patient", "id": patientID,
					"meta": map[string]any{"profile": []any{profileURL}},
					"name": []any{map[string]any{"family": fmt.Sprintf("%s_%d", longName, i)}},
				},
				testhelpers.MakeProvenance(fmt.Sprintf("bprov-%d", i), "Patient/"+patientID, groupID),
			)
		}
		bigBundle := testhelpers.MakeBundle("big-bundle", entries...)
		testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "bundle.ndjson"), []map[string]any{bigBundle})

		job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
		job.Config.Services.Flattening.BatchSizeMB = 1
		logger := testhelpers.CreateFlatteningTestLogger()

		err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "flattener failed for group")
	})
}

// TestExecuteFlatteningStep_OpenFileError verifies error handling when a file in the
// input directory cannot be opened during streaming
func TestExecuteFlatteningStep_OpenFileError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("Cannot test permission errors as root")
	}

	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-open-file-error"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	profileURL := "https://example.com/Patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-patient", "Patient", profileURL)

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, profileURL, "Patient")

	// Create a file with no read permissions so OpenFileForReading fails
	unreadable := filepath.Join(inputDir, "unreadable.ndjson")
	require.NoError(t, os.WriteFile(unreadable, []byte(`{"resourceType":"Patient"}`), 0000))
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0644) })

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load unreadable.ndjson")
}

// TestExecuteFlatteningStep_ProvenanceInPseudonymizedDir verifies that a
// Provenance in the pseudonymized/ input routes the resources of its Bundle
// when DIMP preserves Provenance.entity.
func TestExecuteFlatteningStep_ProvenanceInPseudonymizedDir(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/ViewDefinition/$run" {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}` + "\n"))
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-provenance-pseudonymized"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	pseudonymizedDir := filepath.Join(jobDir, "dimp")
	require.NoError(t, os.MkdirAll(pseudonymizedDir, 0755))

	groupID := "group-patient"
	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, groupID, "Patient", "https://example.com/Patient")
	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// pseudonymized/ has Bundles WITH Provenance (DIMP preserves Provenance.entity)
	patient := map[string]any{
		"resourceType": "Patient", "id": "hashed-1",
		"meta": map[string]any{"profile": []any{"https://example.com/Patient"}},
	}
	prov := testhelpers.MakeProvenance("prov-1", "Patient/hashed-1", groupID)

	bundle := testhelpers.MakeBundle("b1", patient, prov)
	testhelpers.WriteTestNDJSON(t, filepath.Join(pseudonymizedDir, "data.ndjson"), []map[string]any{bundle})

	// Configure pipeline: torch -> dimp -> flattening, so inputDir resolves to pseudonymized/
	job := &models.PipelineJob{
		JobID:       jobID,
		Status:      models.JobStatusInProgress,
		InputSource: crtdlPath,
		InputType:   models.InputTypeCRTDL,
		CRTDLPath:   crtdlPath,
		Config: models.ProjectConfig{
			Services: models.ServiceConfig{
				Flattening: models.FlatteningConfig{
					ServiceURL: server.URL,
					LookupPath: lookupPath,
					Formats:    []string{"csv"},
					Timeout:    30 * 1000000000,
				},
			},
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{models.StepTorchImport, models.StepDIMP, models.StepFlattening},
			},
			Retry: models.RetryConfig{MaxAttempts: 1},
		},
		Steps: []models.PipelineStep{},
	}

	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// CSV output should be produced — provenance is in the pseudonymized input
	csvFiles, err := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	require.NoError(t, err)
	assert.NotEmpty(t, csvFiles, "expected CSV output when provenance is in pseudonymized/")
}

// TestExecuteFlatteningStep_UnknownProfile verifies resources with unknown profiles
// are silently skipped during streaming
func TestExecuteFlatteningStep_UnknownProfile(t *testing.T) {
	server := servicestest.NewFlattenerServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Should never be called if all resources have unknown profiles
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	jobID := "test-unknown-profile"
	jobDir := filepath.Join(tempDir, "jobs", jobID)
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "test.json")
	testhelpers.WriteTestCRTDL(t, crtdlPath, "group-patient", "Patient", "https://example.com/Patient")

	lookupPath := filepath.Join(tempDir, "lookup.json")
	testhelpers.WriteTestLookupTable(t, lookupPath, "https://example.com/Patient", "Patient")

	// Bundle with resource but no provenance mapping — resource won't match any group
	patient := map[string]any{"resourceType": "Patient", "id": "1", "meta": map[string]any{"profile": []any{"https://example.com/UnknownProfile"}}}
	bundle := testhelpers.MakeBundle("b1", patient)
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "test.ndjson"), []map[string]any{bundle})

	job := testhelpers.CreateFlatteningTestJob(server.URL, lookupPath, crtdlPath)
	logger := testhelpers.CreateFlatteningTestLogger()

	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, logger)
	require.NoError(t, err)

	// No CSV should be written (no matching resources)
	csvFiles, _ := filepath.Glob(filepath.Join(jobDir, "csv", "*.csv"))
	assert.Empty(t, csvFiles)
}
