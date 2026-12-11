package testhelpers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// CrtdlWithoutPatientIdentifier is a schema-valid CRTDL whose Patient
// attribute group has no identifier attribute. The enrichment should add
// Patient.identifier so downstream steps (flattening) see the enriched group.
func CrtdlWithoutPatientIdentifier() map[string]any {
	crtdl := ValidCRTDLEnvelope()
	crtdl["dataExtraction"] = map[string]any{
		"attributeGroups": []map[string]any{
			{
				"id":             "patient-group",
				"name":           "PatientPseudonymisiert",
				"groupReference": "https://www.medizininformatik-initiative.de/fhir/core/modul-person/StructureDefinition/PatientPseudonymisiert",
				"attributes": []map[string]any{
					{"attributeRef": "Patient.id", "mustHave": true},
					{"attributeRef": "Patient.gender", "mustHave": false},
				},
			},
		},
	}
	return crtdl
}

func WriteCRTDLFile(t *testing.T, dir, filename string, content map[string]any) string {
	t.Helper()
	path := filepath.Join(dir, filename)
	bytes, err := json.Marshal(content)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, bytes, 0644))
	return path
}
