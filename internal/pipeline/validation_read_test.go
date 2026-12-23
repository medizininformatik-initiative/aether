package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadNDJSONResources_MalformedLineReturnsNoResources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.ndjson")
	require.NoError(t, os.WriteFile(path, []byte("{\"a\":1}\n{broken\n"), 0o644))

	resources, err := readNDJSONResources(path)

	require.Error(t, err)
	assert.Nil(t, resources)
	assert.Contains(t, err.Error(), "failed to parse resource 2")
}
