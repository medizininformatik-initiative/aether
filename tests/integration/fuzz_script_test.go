package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fuzzScript(t *testing.T) string {
	t.Helper()

	path, err := filepath.Abs(filepath.Join("..", "..", "scripts", "fuzz.sh"))
	require.NoError(t, err)

	return path
}

func writeFuzzFixture(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}

	return dir
}

func TestFuzzScriptListFindsTargetsInEveryPackage(t *testing.T) {
	dir := writeFuzzFixture(t, map[string]string{
		"internal/a/a_test.go":       "package a_test\n\nfunc FuzzOne(f *testing.F) {}\nfunc FuzzTwo(f *testing.F) {}\n",
		"internal/b/b_test.go":       "package b\n\nfunc FuzzThree(f *testing.F) {}\n",
		"internal/b/helper.go":       "package b\n\nfunc FuzzNotATest() {}\n",
		"internal/c/c_test.go":       "package c\n\nfunc TestNothing(t *testing.T) {}\n",
		"vendor/v/v_test.go":         "package v\n\nfunc FuzzSample(f *testing.F) {}\n",
		"internal/a/a_other_test.go": "package a\n\nfunc helper() {}\n",
	})

	cmd := exec.Command(fuzzScript(t), "list")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)

	assert.Equal(t, "./internal/a\tFuzzOne\n./internal/a\tFuzzTwo\n./internal/b\tFuzzThree\n", string(out))
}

func TestFuzzScriptRunWithoutTargetFails(t *testing.T) {
	cmd := exec.Command(fuzzScript(t), "run")
	cmd.Dir = t.TempDir()

	require.Error(t, cmd.Run())
}

func TestFuzzScriptRunUnknownTargetFails(t *testing.T) {
	dir := writeFuzzFixture(t, map[string]string{
		"internal/a/a_test.go": "package a\n\nfunc FuzzOne(f *testing.F) {}\n",
	})

	cmd := exec.Command(fuzzScript(t), "run", "FuzzMissing")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()

	require.Error(t, err)
	assert.Contains(t, string(out), "FuzzMissing")
}
