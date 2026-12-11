package testhelpers

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// CaptureStdoutForTest redirects os.Stdout to a pipe and returns a closure that
// stops capture and returns the buffered output. Spinner output is written via
// fmt.Printf to os.Stdout, so this is the only practical way to assert on it
// without changing the Spinner's package-private write path.
func CaptureStdoutForTest(t *testing.T) func() string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	return func() string {
		_ = w.Close()
		os.Stdout = old
		buf, _ := io.ReadAll(r)
		return string(buf)
	}
}
