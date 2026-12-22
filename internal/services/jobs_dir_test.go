package services_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

func TestEnsureJobsDir_CreatesMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "jobs")

	require.NoError(t, services.EnsureJobsDir(path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestEnsureJobsDir_AcceptsWritableDirectoryAndLeavesNoProbeFile(t *testing.T) {
	path := t.TempDir()

	require.NoError(t, services.EnsureJobsDir(path))

	entries, err := os.ReadDir(path)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestEnsureJobsDir_RejectsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	err := services.EnsureJobsDir(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a directory")
}

func TestEnsureJobsDir_RejectsReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	path := t.TempDir()
	require.NoError(t, os.Chmod(path, 0o500))
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })

	err := services.EnsureJobsDir(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not writable")
}
