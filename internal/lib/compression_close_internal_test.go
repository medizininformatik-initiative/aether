package lib

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Close must try both parts, so a failing encoder never leaves the file open,
// and it must report both errors.
func TestCompressionWriter_CloseJoinsEncoderAndFileErrors(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "out.zst"))
	require.NoError(t, err)
	encoder, err := zstd.NewWriter(file)
	require.NoError(t, err)
	writer := &compressionWriter{file: file, encoder: encoder}
	_, err = writer.Write([]byte("data held in the encoder buffer"))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	err = writer.Close()

	require.Error(t, err)
	joined, ok := err.(interface{ Unwrap() []error })
	require.True(t, ok, "Close must return a joined error")
	assert.Len(t, joined.Unwrap(), 2, "the encoder error and the file error")
	assert.ErrorIs(t, err, os.ErrClosed)
}
