package services_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

func TestLoadLookupFileReturnsTablesVersionAndWarnings(t *testing.T) {
	profiles := `[{"url": "https://example.com/Patient", "resourceType": "Patient", "elements": {
		"Patient.name": {"viewDefinition": ` + minimalViewDefinition + `, "children": ["Patient.other"]},
		"Patient.other": {"viewDefinition": ` + minimalViewDefinition + `}
	}}]`
	path := writeLookupFile(t, wrapProfiles("v2.0.0", profiles))

	file, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.NotNil(t, file)
	assert.Equal(t, "v2.0.0", file.Version)
	require.Len(t, file.Warnings, 1)
	assert.Equal(t, "parent-not-prefix", file.Warnings[0].Code)
	require.Len(t, file.Tables, 1)
	assert.Equal(t, "https://example.com/Patient", file.Tables[0].URL)
	assert.Equal(t, "Patient.name", file.Tables[0].Elements["Patient.other"].Parent)
}

func TestLoadLookupFileReportsParentMismatchAndKeepsDerivedParent(t *testing.T) {
	path := writeLookupFile(t, `[{"url": "https://example.com/Patient", "resourceType": "Patient", "elements": {
		"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.family"]},
		"Patient.name.family": {"parent": "Patient.stored", "viewDefinition": `+minimalViewDefinition+`}
	}}]`)

	file, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.Len(t, file.Warnings, 1)
	assert.Equal(t, "parent-mismatch", file.Warnings[0].Code)
	require.Len(t, file.Tables, 1)
	assert.Equal(t, "Patient.name", file.Tables[0].Elements["Patient.name.family"].Parent)
}

func TestLoadLookupFileKeepsReportAndDropsTablesOnDuplicateURL(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.missing"]}}
		},
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {"Patient.name": {"viewDefinition": `+minimalViewDefinition+`}}
		}
	]`)

	file, err := services.LoadLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
	require.NotNil(t, file)
	require.Len(t, file.Warnings, 1)
	assert.Equal(t, "unresolved-child", file.Warnings[0].Code)
	assert.Nil(t, file.Tables)
}

func TestLoadLookupFileKeepsVersionAndDropsTablesOnChildCycle(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v3.1.0", `[{"url": "https://example.com/Patient", "resourceType": "Patient", "elements": {
		"Patient.a": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.b"]},
		"Patient.b": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.a"]}
	}}]`))

	file, err := services.LoadLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")
	require.NotNil(t, file)
	assert.Equal(t, "v3.1.0", file.Version)
	assert.Nil(t, file.Tables)
}

func TestLoadLookupFileKeepsReportAndNamesElementWhenViewDefinitionCannotBeDecoded(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v4.0.0", `[{"url": "https://example.com/Patient", "resourceType": "Patient", "elements": {
		"Patient.name": {"viewDefinition": {"forEach": 5, "forEach": "name"}, "children": ["Patient.name.missing"]}
	}}]`))

	file, err := services.LoadLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Patient.name")
	assert.Contains(t, err.Error(), "https://example.com/Patient")
	require.NotNil(t, file)
	assert.Equal(t, "v4.0.0", file.Version)
	require.Len(t, file.Warnings, 1)
	assert.Equal(t, "unresolved-child", file.Warnings[0].Code)
	assert.Nil(t, file.Tables)
}

func TestLoadLookupFileReturnsNilForUnreadablePath(t *testing.T) {
	file, err := services.LoadLookupFile(filepath.Join(t.TempDir(), "absent.json"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read lookup file")
	assert.Nil(t, file)
}
