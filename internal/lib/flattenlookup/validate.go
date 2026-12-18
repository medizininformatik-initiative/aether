// Package flattenlookup validates flatten-lookup.json files: JSON structure
// via an embedded JSON Schema and cross-reference invariants (child resolution,
// parent uniqueness, cycles, naming convention) via Go code. A lookup file
// stores only the children direction; the parent link is derived from it.
// The stored parent field is deprecated but still accepted.
package flattenlookup

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Severity classifies a finding. Errors make the file invalid; warnings do not.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Finding is a single defect found in a lookup file.
type Finding struct {
	Severity Severity
	Code     string // stable machine-readable identifier, e.g. "unresolved-child"
	Table    string // profile URL of the table, if known
	Element  string // element ID, if known
	Message  string
}

// Table is one decoded lookup table. The package checks only the element
// tree, so the view definition of an element stays raw JSON for the caller.
type Table struct {
	URL          string             `json:"url"`
	ResourceType string             `json:"resourceType"`
	Elements     map[string]Element `json:"elements"`
}

// Element is one element of a lookup table.
type Element struct {
	// Parent is the deprecated stored parent link. The schema rejects an empty
	// string, so a non-empty value means the field is present.
	Parent         string          `json:"parent"`
	Children       []string        `json:"children"`
	ViewDefinition json.RawMessage `json:"viewDefinition"`
}

// Result holds all findings for one validated file.
type Result struct {
	Findings []Finding
	// Version is the version of an object-form file. It is empty for the
	// array form.
	Version string
	// Tables are the decoded lookup tables. The parent values are the ones the
	// file stores. It is nil when the result is not valid.
	Tables []Table
}

// Valid reports whether the file has no error-severity findings.
// Warnings do not make a file invalid.
func (r *Result) Valid() bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			return false
		}
	}
	return true
}

// Option changes what Validate reports.
type Option func(*options)

// options collects the settings an Option sets.
type options struct {
	verbose bool
}

// Verbose adds the findings that only report on style and deprecation, not on
// defects: today the deprecated-parent warning.
func Verbose() Option {
	return func(o *options) { o.verbose = true }
}

// decodeFailure reports an error that the decoder found after the schema pass.
func decodeFailure(err error, version string) *Result {
	return &Result{Findings: []Finding{{
		Severity: SeverityError,
		Code:     "schema-violation",
		Message:  err.Error(),
	}}, Version: version}
}

// decodeAfterSchema decodes a document that passed the schema. It returns a
// result instead of the tables when a key occurs more than one time or when
// the decoder fails. The schema sees only the last value of a duplicate key,
// so a duplicate key is an error even when all its values are valid.
func decodeAfterSchema(data []byte, doc any) ([]Table, string, *Result) {
	var findings []Finding
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		findings = envelopeDuplicateKeys(data)
	}
	profiles, version, err := Unwrap(data)
	if err != nil {
		// Unwrap returns no version on failure. The parsed document holds
		// the version that the schema accepted.
		obj, _ := doc.(map[string]any)
		version, _ = obj["version"].(string)
		if findings != nil {
			return nil, version, &Result{Findings: findings, Version: version}
		}
		return nil, version, decodeFailure(err, version)
	}
	tables, tableFindings, err := decodeTables(profiles)
	if err != nil {
		if findings != nil {
			return nil, version, &Result{Findings: findings, Version: version}
		}
		return nil, version, decodeFailure(err, version)
	}
	findings = append(findings, tableFindings...)
	if findings != nil {
		return nil, version, &Result{Findings: findings, Version: version}
	}
	return tables, version, nil
}

// Validate checks a flatten-lookup.json document and returns all findings.
func Validate(data []byte, opts ...Option) *Result {
	var cfg options
	for _, opt := range opts {
		opt(&cfg)
	}

	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return &Result{Findings: []Finding{{
			Severity: SeverityError,
			Code:     "malformed-json",
			Message:  err.Error(),
		}}}
	}
	if err := compiledSchema().Validate(doc); err != nil {
		var validationErr *jsonschema.ValidationError
		if errors.As(err, &validationErr) {
			// Cross-reference checks need a structurally sound document,
			// so schema violations end the validation here.
			return &Result{Findings: schemaFindings(validationErr)}
		}
		return &Result{Findings: []Finding{{
			Severity: SeverityError,
			Code:     "schema-violation",
			Message:  err.Error(),
		}}}
	}
	tables, version, failure := decodeAfterSchema(data, doc)
	if failure != nil {
		return failure
	}
	result := &Result{Findings: crossRefFindings(tables, cfg), Version: version}
	if result.Valid() {
		result.Tables = tables
	}
	return result
}
