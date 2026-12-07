package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
