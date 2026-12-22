package services_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestParseCRTDL(t *testing.T) {
	t.Run("valid CRTDL", func(t *testing.T) {
		doc, err := services.ParseCRTDL(testhelpers.ValidCRTDLFixture)
		require.NoError(t, err)
		require.NotNil(t, doc)
		require.Len(t, doc.DataExtraction.AttributeGroups, 2)
		assert.Equal(t, "1234", doc.DataExtraction.AttributeGroups[0].ID)
		assert.Equal(t, "TyphusDiagnosis", doc.DataExtraction.AttributeGroups[0].Name)
		assert.NotEmpty(t, doc.DataExtraction.AttributeGroups[0].GroupReference)
		assert.Len(t, doc.DataExtraction.AttributeGroups[0].Attributes, 2)
	})

	t.Run("file not found", func(t *testing.T) {
		_, err := services.ParseCRTDL("/nonexistent/path/test.json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read CRTDL file")
	})

	t.Run("invalid JSON", func(t *testing.T) {
		tempDir := t.TempDir()
		crtdlPath := filepath.Join(tempDir, "test.json")
		err := os.WriteFile(crtdlPath, []byte("not valid json"), 0644)
		require.NoError(t, err)

		_, err = services.ParseCRTDL(crtdlPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "malformed-json")
	})

	t.Run("invalid document", func(t *testing.T) {
		tempDir := t.TempDir()
		crtdlPath := filepath.Join(tempDir, "test.json")
		crtdlJSON := `{"dataExtraction": {"attributeGroups": []}}`
		err := os.WriteFile(crtdlPath, []byte(crtdlJSON), 0644)
		require.NoError(t, err)

		_, err = services.ParseCRTDL(crtdlPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "schema-violation")
	})
}

func TestGetAttributeGroups(t *testing.T) {
	doc := &models.CRTDLDocument{
		DataExtraction: models.DataExtraction{
			AttributeGroups: []models.AttributeGroup{
				{Name: "Group1"},
				{Name: "Group2"},
			},
		},
	}

	groups := services.GetAttributeGroups(doc)
	assert.Len(t, groups, 2)
	assert.Equal(t, "Group1", groups[0].Name)
	assert.Equal(t, "Group2", groups[1].Name)
}

func TestGetAttributeGroups_NilDoc(t *testing.T) {
	groups := services.GetAttributeGroups(nil)
	assert.Nil(t, groups)
}
