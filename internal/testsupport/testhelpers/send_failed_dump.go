package testhelpers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// StageTransferSendInput writes one input file for a transfer_load send step and
// returns the job directory.
func StageTransferSendInput(t *testing.T, jobsDir, jobID string) string {
	t.Helper()
	jobDir := filepath.Join(jobsDir, jobID)
	inputDir := filepath.Join(jobDir, "csv")
	require.NoError(t, os.MkdirAll(inputDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "patient.csv"), []byte("id\n1\n"), 0o600))
	return jobDir
}
