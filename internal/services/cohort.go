package services

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const cohortPatientPrefix = "Patient/"

// utf8BOM is the UTF-8 byte order mark. Some editors write it at the start of
// a text file.
const utf8BOM = "\xEF\xBB\xBF"

// fhirIDPattern is the FHIR id type, which TORCH requires for a patient ID.
var fhirIDPattern = regexp.MustCompile("^[A-Za-z0-9.-]{1,64}$")

// errNoPatientID tells that a cohort has no patient ID.
var errNoPatientID = errors.New("the file contains no patient ID")

// ReadCohortFile reads the cohort file at path and returns its patient IDs, as
// ParseCohort does.
func ReadCohortFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cohort file: %w", err)
	}
	ids, err := ParseCohort(data)
	if err != nil {
		return nil, fmt.Errorf("cohort file %s: %w", path, err)
	}
	return ids, nil
}

// ParseCohort returns the patient IDs of a cohort file in file order. Each ID
// is returned as written: either a bare ID or Patient/<id>.
//
// A UTF-8 byte order mark at the start of data is ignored.
//
// Error texts give the line number only. They never contain a line or an ID,
// because the IDs are patient data.
func ParseCohort(data []byte) ([]string, error) {
	var ids []string
	firstLine := make(map[string]int)
	for i, raw := range strings.Split(strings.TrimPrefix(string(data), utf8BOM), "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		id := strings.TrimPrefix(line, cohortPatientPrefix)
		if !fhirIDPattern.MatchString(id) {
			return nil, fmt.Errorf("line %d is not a patient ID (expected <id> or Patient/<id>)", lineNo)
		}
		if first, seen := firstLine[id]; seen {
			return nil, fmt.Errorf("line %d repeats the patient ID of line %d", lineNo, first)
		}
		firstLine[id] = lineNo
		ids = append(ids, line)
	}
	if len(ids) == 0 {
		return nil, errNoPatientID
	}
	return ids, nil
}
