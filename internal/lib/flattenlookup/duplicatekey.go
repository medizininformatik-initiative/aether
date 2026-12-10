package flattenlookup

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// decodeTables decodes each table on its own, so that a decode failure maps
// to the table that causes it. It returns findings instead of tables when the
// failed tables have duplicate keys.
func decodeTables(profiles json.RawMessage) ([]Table, []Finding, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(profiles, &raw); err != nil {
		return nil, nil, err
	}
	tables := make([]Table, len(raw))
	var findings []Finding
	for i, item := range raw {
		if err := json.Unmarshal(item, &tables[i]); err != nil {
			tableFindings := tableDuplicateKeys(item)
			if len(tableFindings) == 0 {
				return nil, nil, err
			}
			findings = append(findings, tableFindings...)
		}
	}
	if findings != nil {
		return nil, findings, nil
	}
	return tables, nil, nil
}

// tableDuplicateKeys reports each key that occurs more than one time in a
// table, in its elements object or in one of its elements.
func tableDuplicateKeys(item json.RawMessage) []Finding {
	// A generic decode keeps the last value of a duplicate key, which is the
	// value the schema accepted.
	var table map[string]any
	_ = json.Unmarshal(item, &table)
	url, _ := table["url"].(string)

	var findings []Finding
	walkDuplicateKeys(item, func(path []string, key string) {
		finding := Finding{
			Severity: SeverityError,
			Code:     "duplicate-key",
			Table:    url,
			Message:  fmt.Sprintf("key %q occurs more than one time; keep only one value", key),
		}
		switch {
		case len(path) == 0:
		case len(path) == 1 && path[0] == "elements":
			finding.Element = key
			finding.Message = `the element ID occurs more than one time in "elements"; keep only one value`
		case len(path) == 2 && path[0] == "elements":
			finding.Element = path[1]
		default:
			return
		}
		findings = append(findings, finding)
	})
	return findings
}

// envelopeDuplicateKeys reports each key of the file object that occurs more
// than one time.
func envelopeDuplicateKeys(data []byte) []Finding {
	var findings []Finding
	walkDuplicateKeys(data, func(path []string, key string) {
		if len(path) > 0 {
			return
		}
		findings = append(findings, Finding{
			Severity: SeverityError,
			Code:     "duplicate-key",
			Message:  fmt.Sprintf("key %q occurs more than one time in the file object; keep only one value", key),
		})
	})
	return findings
}

// walkDuplicateKeys calls report for each key that occurs more than one time
// in the same JSON object. path holds the keys of the enclosing objects;
// array indexes are not part of it. data must be valid JSON.
func walkDuplicateKeys(data []byte, report func(path []string, key string)) {
	dec := json.NewDecoder(bytes.NewReader(data))
	_ = walkValue(dec, nil, report)
}

func walkValue(dec *json.Decoder, path []string, report func([]string, string)) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		return walkObject(dec, path, report)
	case json.Delim('['):
		return walkArray(dec, path, report)
	}
	return nil
}

func walkObject(dec *json.Decoder, path []string, report func([]string, string)) error {
	seen := make(map[string]int)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		seen[key]++
		if seen[key] == 2 {
			report(path, key)
		}
		if err := walkValue(dec, append(path[:len(path):len(path)], key), report); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

func walkArray(dec *json.Decoder, path []string, report func([]string, string)) error {
	for dec.More() {
		if err := walkValue(dec, path, report); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}
