package testhelpers

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

// HealthyFlattenerURL returns the URL of a flattener that only answers its
// metadata route.
func HealthyFlattenerURL(t *testing.T) string {
	t.Helper()
	server := servicestest.NewFlattenerServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	return server.URL
}

// Helper function to create a test logger
func CreateFlatteningTestLogger() *lib.Logger {
	return lib.NewLogger(lib.LogLevelDebug)
}

// Helper function to create test NDJSON file
func WriteTestNDJSON(t *testing.T, filename string, resources []map[string]any) {
	f, err := os.Create(filename)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()

	for _, res := range resources {
		data, err := json.Marshal(res)
		require.NoError(t, err)
		_, err = f.Write(data)
		require.NoError(t, err)
		_, err = f.WriteString("\n")
		require.NoError(t, err)
	}
}

// MakeProvenance builds a Provenance resource for testing
func MakeProvenance(id string, targetRef string, groupID string) map[string]any {
	return map[string]any{
		"resourceType": "Provenance",
		"id":           id,
		"target": []any{
			map[string]any{"reference": targetRef},
		},
		"entity": []any{
			map[string]any{
				"role": "source",
				"what": map[string]any{
					"identifier": map[string]any{
						"system": models.AttributeGroupNamingSystem,
						"value":  groupID,
					},
				},
			},
		},
	}
}

// MakeBundle creates a Bundle with the given entries
func MakeBundle(id string, entries ...map[string]any) map[string]any {
	entryList := make([]any, 0, len(entries))
	for _, e := range entries {
		entryList = append(entryList, map[string]any{
			"resource": e,
			"request": map[string]any{
				"method": "PUT",
				"url":    e["resourceType"].(string) + "/" + e["id"].(string),
			},
		})
	}
	return map[string]any{
		"resourceType": "Bundle",
		"id":           id,
		"type":         "transaction",
		"entry":        entryList,
	}
}

// Helper function to create a test flattening job
func CreateFlatteningTestJob(serviceURL, lookupPath, crtdlPath string) *models.PipelineJob {
	return &models.PipelineJob{
		JobID:       "test-flattening-job",
		Status:      models.JobStatusInProgress,
		InputSource: crtdlPath,
		InputType:   models.InputTypeCRTDL,
		CRTDLPath:   crtdlPath,
		Config: models.ProjectConfig{
			Services: models.ServiceConfig{
				Flattening: models.FlatteningConfig{
					ServiceURL: serviceURL,
					LookupPath: lookupPath,
					Formats:    []string{"csv"},
					Timeout:    30 * 1000000000, // 30 seconds in nanoseconds
				},
			},
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{models.StepLocalImport, models.StepFlattening},
			},
			Retry: models.RetryConfig{MaxAttempts: 1},
		},
		Steps: []models.PipelineStep{},
	}
}

// ValidCRTDLEnvelope returns the top-level fields, other than dataExtraction,
// that the CRTDL schema requires.
func ValidCRTDLEnvelope() map[string]any {
	return map[string]any{
		"version": "http://json-schema.org/to-be-methodically-defined",
		"cohortDefinition": map[string]any{
			"version": "http://to_be_decided.com/draft-1/schema#",
			"inclusionCriteria": []any{
				[]any{
					map[string]any{
						"context": map[string]any{
							"code": "Patient", "system": "http://example.org/cs", "display": "Patient",
						},
						"termCodes": []any{
							map[string]any{"code": "263495000", "system": "http://snomed.info/sct", "display": "Gender"},
						},
					},
				},
			},
		},
	}
}

// Helper to write a valid CRTDL file with group ID
func WriteTestCRTDL(t *testing.T, path string, groupID, groupName, groupRef string) {
	crtdl := ValidCRTDLEnvelope()
	crtdl["dataExtraction"] = map[string]any{
		"attributeGroups": []map[string]any{
			{
				"id":             groupID,
				"name":           groupName,
				"groupReference": groupRef,
				"attributes": []map[string]any{
					{"attributeRef": groupName + ".id", "mustHave": true},
				},
			},
		},
	}
	data, err := json.Marshal(crtdl)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0644))
}

// Helper to write a valid lookup table file
func WriteTestLookupTable(t *testing.T, path string, profileURL, resourceType string) {
	lookup := []map[string]any{
		{
			"url":          profileURL,
			"resourceType": resourceType,
			"elements": map[string]any{
				resourceType + ".id": map[string]any{
					"viewDefinition": map[string]any{
						"select": []map[string]any{
							{"column": []map[string]any{{"name": "id", "path": "id"}}},
						},
					},
				},
			},
		},
	}
	data, err := json.Marshal(lookup)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0644))
}
