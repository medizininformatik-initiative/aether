package services

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/medizininformatik-initiative/aether/internal/lib/flattenlookup"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// LoadLookupTables loads the lookup tables from a JSON file and drops the
// report. Use LoadLookupFile to get the report too.
func LoadLookupTables(path string) ([]models.LookupTable, error) {
	tables, _, err := LoadLookupFile(path)
	return tables, err
}

// LoadLookupFile reads the lookup file once, validates it, and returns its
// tables and its report. The file is either an array of LookupTable objects
// or an object with the keys "version" and "profiles", where "profiles" holds
// that array. The flattenlookup library validates the raw file, so a file
// whose children lists form a cycle is rejected here and every loaded table
// set is safe for the builder. If the validation fails, the report still
// holds the warnings.
func LoadLookupFile(path string) ([]models.LookupTable, LookupReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, LookupReport{}, fmt.Errorf("failed to read lookup file: %w", err)
	}

	report, err := verifyLookupData(data)
	if err != nil {
		return nil, report, err
	}

	profiles, _, err := flattenlookup.Unwrap(data)
	if err != nil {
		return nil, report, fmt.Errorf("failed to parse lookup file: %w", err)
	}

	var tables []models.LookupTable
	if err := json.Unmarshal(profiles, &tables); err != nil {
		return nil, report, fmt.Errorf("failed to parse lookup file: %w", err)
	}

	NormalizeLookupTables(tables)

	return tables, report, nil
}

// NormalizeLookupTables derives every Parent link from the Children lists.
// Authored parent values are ignored: each Parent is cleared and set to the
// element whose Children list names it. The flattenlookup library rejects a
// child that more than one element claims before this runs, so the derivation
// cannot be ambiguous.
// Authored parent fields are deprecated and dropped without a warning; the
// field will be removed in a future flatten-lookup version.
func NormalizeLookupTables(tables []models.LookupTable) {
	for _, table := range tables {
		for elementID, element := range table.Elements {
			if element.Parent != "" {
				element.Parent = ""
				table.Elements[elementID] = element
			}
		}

		for elementID, element := range table.Elements {
			for _, childID := range element.Children {
				child, exists := table.Elements[childID]
				if !exists {
					continue
				}
				child.Parent = elementID
				table.Elements[childID] = child
			}
		}
	}
}

// GetProfileLookup finds a LookupTable by profile URL
// Returns nil if no matching profile is found
func GetProfileLookup(tables []models.LookupTable, profileURL string) *models.LookupTable {
	for i := range tables {
		if tables[i].URL == profileURL {
			return &tables[i]
		}
	}
	return nil
}

// GetElement retrieves an element from a LookupTable by its element ID
// Returns nil if the element is not found
func GetElement(table *models.LookupTable, elementID string) *models.LookupElement {
	if table == nil || table.Elements == nil {
		return nil
	}
	element, exists := table.Elements[elementID]
	if !exists {
		return nil
	}
	return &element
}

// GetElementChildren returns the child elements of a given element
// Recursively resolves children based on the Children field
func GetElementChildren(table *models.LookupTable, elementID string) []models.LookupElement {
	element := GetElement(table, elementID)
	if element == nil || len(element.Children) == 0 {
		return nil
	}

	var children []models.LookupElement
	for _, childID := range element.Children {
		childElement := GetElement(table, childID)
		if childElement != nil {
			children = append(children, *childElement)
		}
	}
	return children
}
