package services

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/lib/flattenlookup"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// LookupFile is a flatten-lookup file that was read, unwrapped and validated one time.
type LookupFile struct {
	// Tables are the lookup tables with the derived Parent links. It is nil
	// when the file is not valid.
	Tables []models.LookupTable
	// Version is the version of an object-form file. It is empty for the array
	// form.
	Version  string
	Warnings []LookupWarning
}

// LoadLookupFile reads and validates the lookup file one time. The file is
// either an array of LookupTable objects or an object with the keys "version"
// and "profiles", where "profiles" holds that array. The flattenlookup library
// validates the raw file, so a file whose children lists form a cycle is
// rejected here and every loaded table set is safe for the builder.
// If the file cannot be read, the result is nil. If the validation fails, the
// result still holds Version and Warnings, and Tables is nil.
func LoadLookupFile(path string) (*LookupFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read lookup file: %w", err)
	}
	return parseLookupFile(data)
}

// parseLookupFile validates raw lookup-file bytes. Warning findings that share
// a code collapse into one warning.
func parseLookupFile(data []byte) (*LookupFile, error) {
	result := flattenlookup.Validate(data)

	var errorMessages []string
	var warningFindings []flattenlookup.Finding
	for _, finding := range result.Findings {
		if finding.Severity == flattenlookup.SeverityError {
			errorMessages = append(errorMessages, formatFinding(finding))
		} else {
			warningFindings = append(warningFindings, finding)
		}
	}
	file := &LookupFile{Version: result.Version, Warnings: groupWarningsByCode(warningFindings)}

	// The library validates each table alone; uniqueness across tables is
	// checked here because a JSON Schema cannot express it.
	if len(errorMessages) == 0 {
		errorMessages = duplicateURLMessages(result.Tables)
	}
	if len(errorMessages) > 0 {
		return file, fmt.Errorf("invalid lookup file: %s", strings.Join(errorMessages, "; "))
	}

	tables, err := toModelTables(result.Tables)
	if err != nil {
		return file, fmt.Errorf("invalid lookup file: %w", err)
	}
	// The normalization overwrites the stored Parent values, so it runs after
	// the library compared them with the derived links.
	NormalizeLookupTables(tables)
	file.Tables = tables
	return file, nil
}

// toModelTables decodes the view definition of each element. The schema sees
// the last value of a duplicate key, but the decoder fails on the first value
// that has a wrong type, so a schema-valid file can fail here.
func toModelTables(tables []flattenlookup.Table) ([]models.LookupTable, error) {
	result := make([]models.LookupTable, 0, len(tables))
	for _, table := range tables {
		elements := make(map[string]models.LookupElement, len(table.Elements))
		for _, id := range slices.Sorted(maps.Keys(table.Elements)) {
			element := table.Elements[id]
			var view models.ViewDefSnippet
			if err := json.Unmarshal(element.ViewDefinition, &view); err != nil {
				return nil, fmt.Errorf("cannot read the viewDefinition of element %q in table %s: %w", id, table.URL, err)
			}
			elements[id] = models.LookupElement{Parent: element.Parent, Children: element.Children, ViewDefinition: view}
		}
		result = append(result, models.LookupTable{URL: table.URL, ResourceType: table.ResourceType, Elements: elements})
	}
	return result, nil
}

// duplicateURLMessages reports each profile URL that more than one table uses.
func duplicateURLMessages(tables []flattenlookup.Table) []string {
	var messages []string
	urlSet := make(map[string]bool)
	for _, table := range tables {
		if urlSet[table.URL] {
			messages = append(messages, fmt.Sprintf("duplicate profile URL: %s", table.URL))
		}
		urlSet[table.URL] = true
	}
	return messages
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
