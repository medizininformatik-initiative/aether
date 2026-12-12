package services_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

func writeLookupFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flatten-lookup.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

// minimalViewDefinition is the smallest viewDefinition the lookup schema accepts.
const minimalViewDefinition = `{"select": [{"column": [{"name": "family", "path": "name.family", "type": "string"}]}]}`

func TestLoadLookupFileAcceptsValidFile(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.family"]},
				"Patient.name.family": {"viewDefinition": `+minimalViewDefinition+`}
			}
		}
	]`)

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	assert.Empty(t, report.Warnings)
}

func TestLoadLookupFileAggregatesUnresolvedChildrenIntoOneWarning(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.missing", "Patient.name.gone"]}
			}
		}
	]`)

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, "unresolved-child", report.Warnings[0].Code)
	assert.Equal(t, 2, report.Warnings[0].Count)
	assert.Contains(t, report.Warnings[0].Locations, "Patient.name.missing")
	assert.Contains(t, report.Warnings[0].Locations, "Patient.name.gone")
}

func TestLoadLookupFileMergesOneWarningCodeAcrossTables(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/ProfileA",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.missing"]}
			}
		},
		{
			"url": "https://example.com/StructureDefinition/ProfileB",
			"resourceType": "Patient",
			"elements": {
				"Patient.contact": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.contact.missing"]}
			}
		}
	]`)

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, 2, report.Warnings[0].Count)
	assert.Contains(t, report.Warnings[0].Locations, "ProfileA")
	assert.Contains(t, report.Warnings[0].Locations, "ProfileB")
}

func TestLoadLookupFileKeepsDistinctWarningCodesSeparate(t *testing.T) {
	// "Patient.name" has an unresolved child, and "Patient.other" does not
	// extend "Patient.name", so two different warning codes fire.
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.missing", "Patient.other"]},
				"Patient.other": {"viewDefinition": `+minimalViewDefinition+`}
			}
		}
	]`)

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 2)
	assert.Equal(t, "unresolved-child", report.Warnings[0].Code)
	assert.Equal(t, "parent-not-prefix", report.Warnings[1].Code)
}

func TestLoadLookupFileReturnsWarningsWithoutError(t *testing.T) {
	// "Patient.other" does not extend "Patient.name", so the parent-not-prefix
	// warning fires; the file stays valid.
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.other"]},
				"Patient.other": {"viewDefinition": `+minimalViewDefinition+`}
			}
		}
	]`)

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, "parent-not-prefix", report.Warnings[0].Code)
	assert.Equal(t, 1, report.Warnings[0].Count)
}

// TestLoadLookupFileRejectsSchemaViolation shows that LoadLookupFile validates
// against the schema: an element without a viewDefinition violates it.
func TestLoadLookupFileRejectsSchemaViolation(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {}
			}
		}
	]`)

	_, err := loadLookupTables(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema-violation")
}

const profileTable = `{
	"url": "https://example.com/StructureDefinition/TestProfile",
	"resourceType": "Patient",
	"elements": {"Patient.name": {"viewDefinition": ` + minimalViewDefinition + `}}
}`

func wrapProfiles(version, profiles string) string {
	return fmt.Sprintf(`{"version": %q, "profiles": %s}`, version, profiles)
}

func TestLoadLookupFileReportsVersionOfObjectForm(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v1.2.3", "["+profileTable+"]"))

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	assert.Equal(t, "v1.2.3", report.Version)
}

func TestLoadLookupFileReportsNoVersionForArrayForm(t *testing.T) {
	path := writeLookupFile(t, "["+profileTable+"]")

	report, err := services.LoadLookupFile(path)

	require.NoError(t, err)
	assert.Empty(t, report.Version)
}

func TestLoadLookupFileRejectsDuplicateURLInObjectForm(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v1", "["+profileTable+","+profileTable+"]"))

	report, err := services.LoadLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
	assert.Equal(t, "v1", report.Version)
}

func TestLoadLookupFileReportsDuplicateKeyClearly(t *testing.T) {
	path := writeLookupFile(t, `{"version":"v9","profiles":[{"url":5,"url":"u","resourceType":"Patient","elements":{}}]}`)

	_, err := loadLookupTables(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "[duplicate-key]")
	assert.Contains(t, err.Error(), "profile 'u'")
	assert.Contains(t, err.Error(), `"url"`)
	assert.NotContains(t, err.Error(), "cannot unmarshal")
}
