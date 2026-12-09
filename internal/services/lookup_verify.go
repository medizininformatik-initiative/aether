package services

import (
	"fmt"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/lib/flattenlookup"
)

// LookupWarning collects all warning findings of one code.
type LookupWarning struct {
	Code  string
	Count int
	// Locations joins the location of each finding with "; ".
	Locations string
}

// groupWarningsByCode makes one warning per finding code, in the order the
// codes first occur.
func groupWarningsByCode(findings []flattenlookup.Finding) []LookupWarning {
	var codes []string
	locations := make(map[string][]string)
	for _, finding := range findings {
		if _, seen := locations[finding.Code]; !seen {
			codes = append(codes, finding.Code)
		}
		locations[finding.Code] = append(locations[finding.Code], formatFindingLocation(finding))
	}

	var warnings []LookupWarning
	for _, code := range codes {
		warnings = append(warnings, LookupWarning{
			Code:      code,
			Count:     len(locations[code]),
			Locations: strings.Join(locations[code], "; "),
		})
	}
	return warnings
}

// formatFinding renders one finding with its location context.
func formatFinding(finding flattenlookup.Finding) string {
	return fmt.Sprintf("[%s] %s", finding.Code, formatFindingLocation(finding))
}

// formatFindingLocation renders the message of a finding with its location
// context, without the code prefix.
func formatFindingLocation(finding flattenlookup.Finding) string {
	msg := finding.Message
	if finding.Element != "" {
		msg = fmt.Sprintf("element '%s': %s", finding.Element, msg)
	}
	if finding.Table != "" {
		msg = fmt.Sprintf("profile '%s': %s", finding.Table, msg)
	}
	return msg
}
