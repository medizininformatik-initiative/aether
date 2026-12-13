package integration

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

const effectiveGroupURL = "https://www.medizininformatik-initiative.de/fhir/core/modul-person/StructureDefinition/PatientPseudonymisiert"

func effectiveLookupTables() []models.LookupTable {
	return []models.LookupTable{{
		URL:          effectiveGroupURL,
		ResourceType: "Patient",
		Elements: map[string]models.LookupElement{
			"Patient.id":     {},
			"Patient.gender": {},
		},
	}}
}

func TestEffectiveCRTDL_EnrichmentAttributeMissingFromLookupIsFound(t *testing.T) {
	path := testhelpers.WriteCRTDLFile(t, t.TempDir(), "crtdl.json", testhelpers.CrtdlWithoutPatientIdentifier())
	config := models.ProjectConfig{Services: models.ServiceConfig{CRTDLPreprocessing: models.CRTDLPreprocessingConfig{
		Enabled: true,
		Enrichments: []models.GroupEnrichment{{
			GroupReference:  effectiveGroupURL,
			AttributesToAdd: []models.EnrichmentAttribute{{AttributeRef: "Patient.identifier"}},
		}},
	}}}

	doc, err := pipeline.EffectiveCRTDL(config, path)
	require.NoError(t, err)

	err = services.CheckCRTDLAgainstLookup(doc, effectiveLookupTables())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Patient.identifier")
}

func TestEffectiveCRTDL_PreprocessingDisabledKeepsOriginal(t *testing.T) {
	path := testhelpers.WriteCRTDLFile(t, t.TempDir(), "crtdl.json", testhelpers.CrtdlWithoutPatientIdentifier())

	doc, err := pipeline.EffectiveCRTDL(models.ProjectConfig{}, path)
	require.NoError(t, err)

	assert.NoError(t, services.CheckCRTDLAgainstLookup(doc, effectiveLookupTables()))
}

func TestEffectiveCRTDL_ReportsMissingFile(t *testing.T) {
	_, err := pipeline.EffectiveCRTDL(models.ProjectConfig{}, filepath.Join(t.TempDir(), "absent.json"))

	require.Error(t, err)
}
