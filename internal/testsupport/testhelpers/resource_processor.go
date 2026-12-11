package testhelpers

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// LogLine returns the one log line that contains message.
func LogLine(t *testing.T, logs *bytes.Buffer, message string) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, message) {
			found = append(found, line)
		}
	}
	require.Len(t, found, 1, "log lines with %q", message)
	return found[0]
}
