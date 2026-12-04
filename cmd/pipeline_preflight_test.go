package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

const preflightLookup = `[
	{
		"url": "https://www.medizininformatik-initiative.de/fhir/core/modul-diagnose/StructureDefinition/Diagnose",
		"resourceType": "Condition",
		"elements": {
			"Condition.code": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}},
			"Condition.encounter": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}}
		}
	},
	{
		"url": "https://www.medizininformatik-initiative.de/fhir/core/modul-fall/StructureDefinition/KontaktGesundheitseinrichtung",
		"resourceType": "Encounter",
		"elements": {
			"Encounter.hospitalization": {"viewDefinition": {"select": [{"column": [{"name": "c", "path": "id", "type": "string"}]}]}}
		}
	}
]`

// preflightConfig returns a config that enables the given steps and needs no
// service other than the flattener.
func preflightConfig(t *testing.T, flattenerURL string, steps ...models.StepName) *models.ProjectConfig {
	t.Helper()
	lookupPath := filepath.Join(t.TempDir(), "flatten-lookup.json")
	require.NoError(t, os.WriteFile(lookupPath, []byte(preflightLookup), 0o644))

	config := models.DefaultConfig()
	config.Pipeline.EnabledSteps = steps
	config.Services.TORCH.BaseURL = ""
	config.Services.Flattening.LookupPath = lookupPath
	config.Services.Flattening.ServiceURL = flattenerURL
	config.Retry = models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}
	return &config
}

// useMismatchingLookup replaces the lookup file with one that lacks the
// profiles of the CRTDL fixture.
func useMismatchingLookup(t *testing.T, config *models.ProjectConfig) {
	t.Helper()
	lookup := `[{"url": "https://example.com/StructureDefinition/TestProfile", "resourceType": "Patient", "elements": {"Patient.name": {"viewDefinition": {"select": [{"column": [{"name": "family", "path": "name.family", "type": "string"}]}]}}}}]`
	require.NoError(t, os.WriteFile(config.Services.Flattening.LookupPath, []byte(lookup), 0o644))
}

func metadataServer(t *testing.T, status int, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fhir/metadata" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		requests.Add(1)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(servicestest.FlattenerCapabilityStatement))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestPreflightStart_FailsWhenFlattenerDoesNotAnswer(t *testing.T) {
	var requests atomic.Int32
	server := metadataServer(t, http.StatusInternalServerError, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "services.flattening.service_url ("+server.URL+")")
	assert.Equal(t, int32(1), requests.Load())
}

func TestPreflightStart_PassesWhenFlattenerAnswers(t *testing.T) {
	var requests atomic.Int32
	server := metadataServer(t, http.StatusOK, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	assert.Equal(t, int32(1), requests.Load())
}

func TestPreflightStart_FailsWhenServiceIsNotAFlattener(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"resourceType":"CapabilityStatement","rest":[{"mode":"server","resource":[{"type":"Patient"}]}]}`))
	}))
	t.Cleanup(server.Close)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "is not a flattener")
}

func TestPreflightStart_DoesNotProbeFlattenerWhenStepDisabled(t *testing.T) {
	var requests atomic.Int32
	server := metadataServer(t, http.StatusInternalServerError, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))
	require.NoError(t, err)
	assert.Equal(t, int32(0), requests.Load())
}

func TestPreflightStart_FailsWhenFlattenerRefusesConnection(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	closedURL := server.URL
	server.Close()
	config := preflightConfig(t, closedURL, models.StepLocalImport, models.StepFlattening)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "does not answer at")
}

func TestPreflightStart_FailsWhenFlattenerURLIsMissing(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "flattener check failed")
	assert.Contains(t, err.Error(), "service_url")
}

func TestPreflightStart_FailsWhenCRTDLDoesNotMatchLookup(t *testing.T) {
	var requests atomic.Int32
	server := metadataServer(t, http.StatusOK, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)
	useMismatchingLookup(t, config)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), "modul-diagnose/StructureDefinition/Diagnose")
	assert.Equal(t, int32(0), requests.Load())
}

func TestPreflightStart_DoesNotCheckCRTDLAgainstLookupWhenFlatteningDisabled(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport)
	useMismatchingLookup(t, config)

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
}

func TestRunPipelineStart_CRTDLMismatchStopsBeforeJobDirectoryExists(t *testing.T) {
	startFlags(t, "", "", false)
	var requests atomic.Int32
	server := metadataServer(t, http.StatusOK, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)
	useMismatchingLookup(t, config)
	configPath, jobsDir := writeStartConfig(t, "pipeline:\n  enabled_steps:\n    - local_import\n    - flattening\nservices:\n  flattening:\n    lookup_path: \""+
		config.Services.Flattening.LookupPath+"\"\n    service_url: \""+server.URL+"\"\n")

	err := runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture, writeImportDir(t)})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	entries, readErr := os.ReadDir(jobsDir)
	if readErr == nil {
		assert.Empty(t, entries)
	}
}

func TestPreflightStart_FailsWhenLookupFileIsMissing(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.Flattening.LookupPath = filepath.Join(t.TempDir(), "missing.json")

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup file check failed")
}

func TestPreflightStart_FailsWhenCRTDLFileIsMissing(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport)

	_, err := preflightStart(config, filepath.Join(t.TempDir(), "missing.json"), lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL check failed")
}

func TestPreflightStart_FailsWhenServiceIsUnreachable(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	closedURL := server.URL
	server.Close()
	config := preflightConfig(t, "", models.StepLocalImport, models.StepDIMP)
	config.Services.DIMP.URL = closedURL

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "service connectivity check failed")
}

// The object form of the lookup file must give the same tables to the CRTDL
// check as the array form, and the version must reach the caller.
func TestPreflightStart_ChecksCRTDLAgainstObjectFormLookup(t *testing.T) {
	var requests atomic.Int32
	server := metadataServer(t, http.StatusOK, &requests)
	config := preflightConfig(t, server.URL, models.StepLocalImport, models.StepFlattening)
	objectForm := `{"version": "v2.0.0", "profiles": ` + preflightLookup + `}`
	require.NoError(t, os.WriteFile(config.Services.Flattening.LookupPath, []byte(objectForm), 0o644))

	report, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", report.Version)
}

const preflightDiagnoseURL = "https://www.medizininformatik-initiative.de/fhir/core/modul-diagnose/StructureDefinition/Diagnose"

func TestPreflightStart_ChecksEnrichedCRTDLAgainstLookup(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:  preflightDiagnoseURL,
			AttributesToAdd: []models.EnrichmentAttribute{{AttributeRef: "Condition.enriched"}},
		}},
	}

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), "Condition.enriched")
}

func TestPreflightStart_ChecksGroupThatEnrichmentCreates(t *testing.T) {
	const newProfile = "https://example.com/StructureDefinition/CreatedProfile"
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:    newProfile,
			CreateIfNotExists: &models.CreateGroupConfig{GroupName: "Created"},
			AttributesToAdd:   []models.EnrichmentAttribute{{AttributeRef: "Condition.code"}},
		}},
	}

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, err.Error(), newProfile)
}

func TestPreflightStart_LogsLookupWarningsWhenCRTDLDoesNotMatchLookup(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.Flattening.LookupPath = writeParentMismatchLookup(t)
	var logOutput bytes.Buffer

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLoggerWithWriter(lib.LogLevelInfo, &logOutput))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRTDL does not match the lookup file")
	assert.Contains(t, logOutput.String(), "parent-not-prefix 2")
}

func TestPreflightStart_ReportsEnrichmentErrorAsPreprocessingProblem(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled:         true,
		EnrichmentsPath: filepath.Join(t.TempDir(), "missing-enrichments.json"),
	}

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.crtdl_preprocessing")
	assert.NotContains(t, err.Error(), "Correct the CRTDL file")
}

func TestPreflightStart_FailsWhenEnrichmentProducesInvalidCRTDL(t *testing.T) {
	config := preflightConfig(t, "", models.StepLocalImport, models.StepFlattening)
	config.Services.CRTDLPreprocessing = models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:    "https://example.com/StructureDefinition/CreatedProfile",
			CreateIfNotExists: &models.CreateGroupConfig{GroupName: "TyphusDiagnosis"},
			AttributesToAdd:   []models.EnrichmentAttribute{{AttributeRef: "Condition.code"}},
		}},
	}

	_, err := preflightStart(config, startCRTDLFixture, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate-csv-filename")
	assert.Contains(t, err.Error(), "services.crtdl_preprocessing")
}
