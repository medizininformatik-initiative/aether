package services_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

const (
	checkProfileURL      = "https://example.com/StructureDefinition/TestProfile"
	checkOtherProfileURL = "https://example.com/StructureDefinition/OtherProfile"
)

func checkLookupTables() []models.LookupTable {
	return []models.LookupTable{{
		URL:          checkProfileURL,
		ResourceType: "Patient",
		Elements: map[string]models.LookupElement{
			"Patient.name":   {},
			"Patient.gender": {},
		},
	}}
}

func checkDoc(groups ...models.AttributeGroup) *models.CRTDLDocument {
	return &models.CRTDLDocument{DataExtraction: models.DataExtraction{AttributeGroups: groups}}
}

func TestCheckCRTDLAgainstLookup_AcceptsMatchingCRTDL(t *testing.T) {
	doc := checkDoc(models.AttributeGroup{
		ID: "g1", Name: "patient", GroupReference: checkProfileURL,
		Attributes: []models.Attribute{{AttributeRef: "Patient.name"}, {AttributeRef: "Patient.gender"}},
	})

	assert.NoError(t, services.CheckCRTDLAgainstLookup(doc, checkLookupTables()))
}

func TestCheckCRTDLAgainstLookup_NamesGroupAndProfileOfMissingGroupReference(t *testing.T) {
	doc := checkDoc(models.AttributeGroup{
		ID: "g2", Name: "other", GroupReference: checkOtherProfileURL,
	})

	err := services.CheckCRTDLAgainstLookup(doc, checkLookupTables())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "other")
	assert.Contains(t, err.Error(), "g2")
	assert.Contains(t, err.Error(), checkOtherProfileURL)
}

func TestCheckCRTDLAgainstLookup_NamesGroupAttributeRefAndProfileOfMissingElement(t *testing.T) {
	doc := checkDoc(models.AttributeGroup{
		ID: "g1", Name: "patient", GroupReference: checkProfileURL,
		Attributes: []models.Attribute{{AttributeRef: "Patient.name"}, {AttributeRef: "Patient.birthDate"}},
	})

	err := services.CheckCRTDLAgainstLookup(doc, checkLookupTables())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "patient")
	assert.Contains(t, err.Error(), "g1")
	assert.Contains(t, err.Error(), "Patient.birthDate")
	assert.Contains(t, err.Error(), checkProfileURL)
	assert.NotContains(t, err.Error(), "Patient.name")
}

func TestCheckCRTDLAgainstLookup_ReportsAllFindingsInCRTDLOrder(t *testing.T) {
	doc := checkDoc(
		models.AttributeGroup{
			ID: "g1", Name: "patient", GroupReference: checkProfileURL,
			Attributes: []models.Attribute{{AttributeRef: "Patient.birthDate"}, {AttributeRef: "Patient.deceased"}},
		},
		models.AttributeGroup{
			ID: "g2", Name: "other", GroupReference: checkOtherProfileURL,
			Attributes: []models.Attribute{{AttributeRef: "Other.code"}},
		},
	)

	err := services.CheckCRTDLAgainstLookup(doc, checkLookupTables())

	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, "Patient.birthDate")
	assert.Contains(t, msg, "Patient.deceased")
	assert.Contains(t, msg, checkOtherProfileURL)
	assert.NotContains(t, msg, "Other.code")
	assert.Less(t, strings.Index(msg, "Patient.birthDate"), strings.Index(msg, "Patient.deceased"))
	assert.Less(t, strings.Index(msg, "Patient.deceased"), strings.Index(msg, checkOtherProfileURL))
}

func TestCheckCRTDLAgainstLookup_AcceptsCRTDLWithoutGroups(t *testing.T) {
	assert.NoError(t, services.CheckCRTDLAgainstLookup(checkDoc(), checkLookupTables()))
}

func TestCheckCRTDLAgainstLookup_AcceptsGroupWithoutAttributes(t *testing.T) {
	doc := checkDoc(models.AttributeGroup{ID: "g1", Name: "patient", GroupReference: checkProfileURL})

	assert.NoError(t, services.CheckCRTDLAgainstLookup(doc, checkLookupTables()))
}
