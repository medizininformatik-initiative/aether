package services

import (
	"errors"
	"fmt"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// CheckCRTDLAgainstLookup checks that the lookup tables cover the CRTDL. Each
// group reference must be a table URL, and each attribute reference must be an
// element ID of the table of its group. The error lists all findings in CRTDL
// order. A group with a missing table is listed once, without its attributes.
func CheckCRTDLAgainstLookup(doc *models.CRTDLDocument, tables []models.LookupTable) error {
	var findings []string
	for _, group := range GetAttributeGroups(doc) {
		table := GetProfileLookup(tables, group.GroupReference)
		if table == nil {
			findings = append(findings, fmt.Sprintf("group %q (id %q): profile %q is not in the lookup file",
				group.Name, group.ID, group.GroupReference))
			continue
		}
		for _, attr := range group.Attributes {
			if GetElement(table, attr.AttributeRef) == nil {
				findings = append(findings, fmt.Sprintf("group %q (id %q): attributeRef %q is not an element of profile %q",
					group.Name, group.ID, attr.AttributeRef, group.GroupReference))
			}
		}
	}
	if len(findings) == 0 {
		return nil
	}
	return errors.New("CRTDL does not match the lookup file:\n  " + strings.Join(findings, "\n  ") +
		"\n\nUse a lookup file from the same ontology release as the CRTDL, or correct the CRTDL")
}
