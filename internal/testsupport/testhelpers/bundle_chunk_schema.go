package testhelpers

import (
	"encoding/json"
	"fmt"
)

// MustMarshalJSON marshals data to JSON bytes, panicking on error
func MustMarshalJSON(data any) []byte {
	bytes, err := json.Marshal(data)
	if err != nil {
		panic(fmt.Sprintf("Failed to marshal JSON: %v", err))
	}
	return bytes
}
