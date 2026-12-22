package services

import (
	"fmt"
	"os"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// ParseCRTDL parses a CRTDL file, validates it, and returns the document
// structure
func ParseCRTDL(path string) (*models.CRTDLDocument, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read CRTDL file: %w", err)
	}
	return parseAndVerifyCRTDL(data)
}

// GetAttributeGroups returns all attribute groups from a CRTDL document
func GetAttributeGroups(doc *models.CRTDLDocument) []models.AttributeGroup {
	if doc == nil {
		return nil
	}
	return doc.DataExtraction.AttributeGroups
}
