package lib_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

func TestFileExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "present.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0644))

	tests := []struct {
		name string
		path string
		want bool
	}{
		{"existing file", file, true},
		{"existing directory", dir, true},
		{"missing path", filepath.Join(dir, "absent.txt"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, lib.FileExists(tt.path))
		})
	}
}

func TestDirExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "regular.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0644))

	tests := []struct {
		name string
		path string
		want bool
	}{
		{"existing directory", dir, true},
		{"file is not a directory", file, false},
		{"missing path", filepath.Join(dir, "nope"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, lib.DirExists(tt.path))
		})
	}
}

func TestGetFileSize(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sized.txt")
	require.NoError(t, os.WriteFile(file, []byte("hello"), 0644))

	tests := []struct {
		name string
		path string
		want int64
	}{
		{"size of existing file", file, 5},
		{"missing file yields zero", filepath.Join(dir, "absent.txt"), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, lib.GetFileSize(tt.path))
		})
	}
}

func TestGetFileModTime(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "dated.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0644))
	modTime := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(file, modTime, modTime))

	assert.True(t, modTime.Equal(lib.GetFileModTime(file)))
	assert.True(t, lib.GetFileModTime(filepath.Join(dir, "absent.txt")).IsZero())
}

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple name",
			input:    "Patient",
			expected: "Patient",
		},
		{
			name:     "name with spaces",
			input:    "standard pat",
			expected: "standard pat",
		},
		{
			name:     "forward slash",
			input:    "Condition/Diagnosis",
			expected: "Condition_Diagnosis",
		},
		{
			name:     "backslash",
			input:    "path\\name",
			expected: "path_name",
		},
		{
			name:     "colon",
			input:    "name:value",
			expected: "name_value",
		},
		{
			name:     "asterisk",
			input:    "name*pattern",
			expected: "name_pattern",
		},
		{
			name:     "question mark",
			input:    "name?query",
			expected: "name_query",
		},
		{
			name:     "double quotes",
			input:    "name\"quoted\"",
			expected: "name_quoted_",
		},
		{
			name:     "angle brackets",
			input:    "name<Test>",
			expected: "name_Test_",
		},
		{
			name:     "pipe",
			input:    "name|value",
			expected: "name_value",
		},
		{
			name:     "complex combination",
			input:    "MII_PR_Person:Patient<Test>",
			expected: "MII_PR_Person_Patient_Test_",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "only special characters",
			input:    "/:*?\"<>|",
			expected: "________",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := lib.SanitizeFilename(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestDirHasEntries(t *testing.T) {
	dir := t.TempDir()
	withFile := filepath.Join(dir, "with-file")
	require.NoError(t, os.MkdirAll(withFile, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(withFile, "a.txt"), []byte("data"), 0644))
	withSubdir := filepath.Join(dir, "with-subdir")
	require.NoError(t, os.MkdirAll(filepath.Join(withSubdir, "nested"), 0755))
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.MkdirAll(empty, 0755))

	tests := []struct {
		name string
		path string
		want bool
	}{
		{"directory with a file", withFile, true},
		{"directory with a subdirectory", withSubdir, true},
		{"empty directory", empty, false},
		{"missing directory", filepath.Join(dir, "absent"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lib.DirHasEntries(tt.path)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDirHasEntries_ReportsAPathThatIsNotADirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0644))

	_, err := lib.DirHasEntries(file)

	assert.Error(t, err)
}

func TestRemoveDirContents_RemovesEntriesAndKeepsTheDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("data"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "nested", "deep"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "nested", "deep", "b.txt"), []byte("data"), 0644))

	require.NoError(t, lib.RemoveDirContents(dir))

	assert.True(t, lib.DirExists(dir))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestRemoveDirContents_AcceptsAMissingDirectoryAndDoesNotCreateIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")

	require.NoError(t, lib.RemoveDirContents(dir))

	assert.False(t, lib.DirExists(dir))
}

func TestDirHasEntries_ReportsAPathBelowARegularFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0644))

	hasEntries, err := lib.DirHasEntries(filepath.Join(file, "child"))

	require.Error(t, err, "a path that cannot be opened is not an empty directory")
	assert.False(t, os.IsNotExist(err))
	assert.False(t, hasEntries)
}

func TestRemoveDirContents_ReportsAPathThatIsNotADirectoryAndKeepsTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0644))

	err := lib.RemoveDirContents(file)

	require.Error(t, err, "a path that cannot be read as a directory is not a missing directory")
	content, readErr := os.ReadFile(file)
	require.NoError(t, readErr)
	assert.Equal(t, "data", string(content))
}
