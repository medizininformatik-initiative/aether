package testhelpers

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/send"
)

const S3ResumeJob = "job-s3"

// S3ResumeRequest writes one file per Name with the content "<name>\n" and
// returns an s3_upload request for them.
func S3ResumeRequest(t *testing.T, names ...string) send.Request {
	t.Helper()
	dir := t.TempDir()
	files := make([]send.File, len(names))
	for i, name := range names {
		path := filepath.Join(dir, name)
		WriteSendFile(t, path, name+"\n")
		files[i] = send.File{Path: path, Name: name}
	}
	return send.Request{
		JobID:  S3ResumeJob,
		Config: S3SendConfig(),
		Retry:  FastRetryConfig(),
		Files:  files,
		State:  send.State{ManifestPath: filepath.Join(dir, "upload_manifest.json")},
	}
}

func RawSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
