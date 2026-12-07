package flattenlookup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Unwrap returns the array of lookup tables and the version of a lookup file.
// A file is either a top-level array of tables (the array form, no version)
// or an object with the keys "version" and "profiles" (the object form).
// Unwrap does not check the content of the tables.
func Unwrap(data []byte) (profiles json.RawMessage, version string, err error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, "", errors.New("lookup file is empty")
	}
	switch trimmed[0] {
	case '[':
		return data, "", nil
	case '{':
		var envelope struct {
			Version  string          `json:"version"`
			Profiles json.RawMessage `json:"profiles"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			return nil, "", fmt.Errorf("parse lookup file object: %w", err)
		}
		return envelope.Profiles, envelope.Version, nil
	default:
		return nil, "", fmt.Errorf("lookup file must be an array or an object, got %q", trimmed[:1])
	}
}
