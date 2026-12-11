package testhelpers

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// MutateCRTDLBytes loads the valid fixture, applies the mutation, and
// returns the result as JSON bytes.
func MutateCRTDLBytes(t *testing.T, mutate func(doc map[string]any)) []byte {
	t.Helper()
	data, err := os.ReadFile(ValidCRTDLFixture)
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(data, &doc))
	mutate(doc)

	mutated, err := json.Marshal(doc)
	require.NoError(t, err)
	return mutated
}
