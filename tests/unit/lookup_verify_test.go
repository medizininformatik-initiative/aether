package unit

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

func TestVerifyLookupFileAcceptsValidFile(t *testing.T) {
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

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	assert.Empty(t, report.Warnings)
}

func TestVerifyLookupFileAggregatesUnresolvedChildrenIntoOneWarning(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {"viewDefinition": `+minimalViewDefinition+`, "children": ["Patient.name.missing", "Patient.name.gone"]}
			}
		}
	]`)

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, "unresolved-child", report.Warnings[0].Code)
	assert.Equal(t, 2, report.Warnings[0].Count)
	assert.Contains(t, report.Warnings[0].Locations, "Patient.name.missing")
	assert.Contains(t, report.Warnings[0].Locations, "Patient.name.gone")
}

func TestVerifyLookupFileMergesOneWarningCodeAcrossTables(t *testing.T) {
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

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, 2, report.Warnings[0].Count)
	assert.Contains(t, report.Warnings[0].Locations, "ProfileA")
	assert.Contains(t, report.Warnings[0].Locations, "ProfileB")
}

func TestVerifyLookupFileKeepsDistinctWarningCodesSeparate(t *testing.T) {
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

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 2)
	assert.Equal(t, "unresolved-child", report.Warnings[0].Code)
	assert.Equal(t, "parent-not-prefix", report.Warnings[1].Code)
}

func TestVerifyLookupFileReturnsWarningsWithoutError(t *testing.T) {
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

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, "parent-not-prefix", report.Warnings[0].Code)
	assert.Equal(t, 1, report.Warnings[0].Count)
}

func TestVerifyLookupFileRejectsDuplicateURL(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {"Patient.name": {"viewDefinition": `+minimalViewDefinition+`}}
		},
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {"Patient.name": {"viewDefinition": `+minimalViewDefinition+`}}
		}
	]`)

	_, err := services.VerifyLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
}

func TestVerifyLookupFileReturnsWarningsWithError(t *testing.T) {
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

	report, err := services.VerifyLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
	require.Len(t, report.Warnings, 1)
	assert.Equal(t, "unresolved-child", report.Warnings[0].Code)
}

func TestVerifyLookupFileRejectsMissingFile(t *testing.T) {
	_, err := services.VerifyLookupFile(filepath.Join(t.TempDir(), "absent.json"))
	require.Error(t, err)
}

// TestLoadLookupTablesRejectsSchemaViolation shows that LoadLookupTables uses
// the flattenlookup library as its validator: an element without a
// viewDefinition violates the schema, which the old field checks did not see.
func TestLoadLookupTablesRejectsSchemaViolation(t *testing.T) {
	path := writeLookupFile(t, `[
		{
			"url": "https://example.com/StructureDefinition/TestProfile",
			"resourceType": "Patient",
			"elements": {
				"Patient.name": {}
			}
		}
	]`)

	_, err := services.LoadLookupTables(path)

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

func TestVerifyLookupFileReportsVersionOfObjectForm(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v1.2.3", "["+profileTable+"]"))

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	assert.Equal(t, "v1.2.3", report.Version)
}

func TestVerifyLookupFileReportsNoVersionForArrayForm(t *testing.T) {
	path := writeLookupFile(t, "["+profileTable+"]")

	report, err := services.VerifyLookupFile(path)

	require.NoError(t, err)
	assert.Empty(t, report.Version)
}

func TestVerifyLookupFileRejectsDuplicateURLInObjectForm(t *testing.T) {
	path := writeLookupFile(t, wrapProfiles("v1", "["+profileTable+","+profileTable+"]"))

	report, err := services.VerifyLookupFile(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate profile URL")
	assert.Equal(t, "v1", report.Version)
}
