package lib_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

func TestCreateFileWriter_PlainWritesBytesUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.ndjson")

	w, err := lib.CreateFileWriter(path, false, "default")
	require.NoError(t, err)
	_, err = w.Write([]byte("{\"a\":1}\n"))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{\"a\":1}\n", string(got))
}

func TestCreateFileWriter_CompressedWritesZstd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.ndjson.zst")

	w, err := lib.CreateFileWriter(path, true, "default")
	require.NoError(t, err)
	_, err = w.Write([]byte("{\"a\":1}\n"))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotEqual(t, "{\"a\":1}\n", string(raw))
	count, err := lib.CountResourcesInFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

func TestCreateFileWriter_InvalidPathFails(t *testing.T) {
	_, err := lib.CreateFileWriter("/nonexistent/dir/out", false, "default")

	assert.Error(t, err)
}
