package models_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestSendManifest_LoadMissingFileReturnsNil(t *testing.T) {
	loaded, err := models.LoadSendManifest(filepath.Join(t.TempDir(), "missing.json"))
	require.NoError(t, err)
	assert.Nil(t, loaded)
}

func TestSendManifest_LoadCorruptFileReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transfer_manifest.json")
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o644))

	loaded, err := models.LoadSendManifest(path)
	require.Error(t, err)
	assert.Nil(t, loaded)
}

func TestSendManifest_LoadFilesAsArrayReturnsOldFormatError(t *testing.T) {
	for name, files := range map[string]string{
		"with record":   `[{"local_path":"a.csv","s3_key":"job-1/a.csv"}]`,
		"empty":         `[]`,
		"after a space": "\n  []",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "upload_manifest.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"job_id":"job-1","files":`+files+`}`), 0o644))

			loaded, err := models.LoadSendManifest(path)

			assert.ErrorIs(t, err, models.ErrOldSendManifestFormat)
			assert.Nil(t, loaded)
		})
	}
}

func TestSendManifest_LoadCorruptFileIsNotOldFormatError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload_manifest.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"job_id":"job-1","files":"text"}`), 0o644))

	_, err := models.LoadSendManifest(path)

	require.Error(t, err)
	assert.NotErrorIs(t, err, models.ErrOldSendManifestFormat)
}

func TestSendManifest_TracksUploadedFiles(t *testing.T) {
	m := models.NewSendManifest("job-1", models.SendTarget{URL: "https://dsf.example"})

	assert.Equal(t, "job-1", m.JobID)
	assert.NotZero(t, m.StartedAt)
	assert.Nil(t, m.CompletedAt)
	assert.False(t, m.HasRecordWithHash("a.csv", "h1"))

	m.Record("a.csv", "h1")
	assert.True(t, m.HasRecordWithHash("a.csv", "h1"))
	assert.False(t, m.HasRecordWithHash("a.csv", "h2"), "other content is not on the server")
	assert.False(t, m.HasRecordWithHash("b.csv", "h1"))

	m.Record("a.csv", "h2")
	assert.True(t, m.HasRecordWithHash("a.csv", "h2"))
	assert.False(t, m.HasRecordWithHash("a.csv", "h1"), "the new upload replaces the old content")
	assert.Len(t, m.Files, 1)

	m.MarkCompleted()
	assert.NotNil(t, m.CompletedAt)
}

func TestSendManifest_SaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transfer_manifest.json")

	m := models.NewSendManifest("job-1", models.SendTarget{URL: "https://dsf.example"})
	m.Record("a.csv", "h1")
	m.Record("sub/b.csv", "h2")
	m.MarkCompleted()

	require.NoError(t, models.SaveSendManifest(m, path))
	assert.NoFileExists(t, path+".tmp")

	loaded, err := models.LoadSendManifest(path)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	assert.Equal(t, "job-1", loaded.JobID)
	assert.True(t, loaded.IsFor("job-1", models.SendTarget{URL: "https://dsf.example"}))
	assert.NotNil(t, loaded.CompletedAt)
	assert.True(t, loaded.HasRecordWithHash("a.csv", "h1"))
	assert.True(t, loaded.HasRecordWithHash("sub/b.csv", "h2"))
	assert.False(t, loaded.HasRecordWithHash("c.csv", "h1"))
}

func TestSendManifest_IsForComparesJobAndTarget(t *testing.T) {
	target := models.SendTarget{URL: "https://dsf.example", ProjectIdentifier: "p1"}
	m := models.NewSendManifest("job-1", target)

	assert.True(t, m.IsFor("job-1", target))
	assert.False(t, m.IsFor("job-2", target))
	assert.False(t, m.IsFor("job-1", models.SendTarget{URL: "https://other.example", ProjectIdentifier: "p1"}))
	assert.False(t, m.IsFor("job-1", models.SendTarget{URL: "https://dsf.example", ProjectIdentifier: "p2"}))
}

func TestSendManifest_LoadedWithoutFilesRecordsUploads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transfer_manifest.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"job_id":"job-1","files":null}`), 0o644))

	loaded, err := models.LoadSendManifest(path)
	require.NoError(t, err)
	loaded.Record("a.csv", "h1")

	assert.True(t, loaded.HasRecordWithHash("a.csv", "h1"))
}

func TestGetTransferManifestPath(t *testing.T) {
	assert.Equal(t, "/jobs/job-123/transfer_manifest.json", models.GetTransferManifestPath("/jobs/job-123"))
}

func TestSendManifest_LoadsTransferManifestOfTheCurrentVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transfer_manifest.json")
	literal := `{"job_id":"job-1","target":{"url":"https://dsf.example","project_identifier":"p1"},"started_at":"2026-01-01T00:00:00Z","files":{"a.csv":{"sha256":"h1","uploaded_at":"2026-01-01T00:00:00Z"}}}`
	require.NoError(t, os.WriteFile(path, []byte(literal), 0o644))

	loaded, err := models.LoadSendManifest(path)

	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.True(t, loaded.IsFor("job-1", models.SendTarget{URL: "https://dsf.example", ProjectIdentifier: "p1"}))
	assert.False(t, loaded.IsFor("job-1", models.SendTarget{URL: "https://dsf.example", ProjectIdentifier: "p1", Bucket: "b"}))
	assert.True(t, loaded.HasRecordWithHash("a.csv", "h1"))
}

func TestSendManifest_SaveLeavesNoTempFileAndKeepsBucket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload_manifest.json")
	m := models.NewSendManifest("job-1", models.SendTarget{URL: "https://s3.example", Bucket: "b"})

	require.NoError(t, models.SaveSendManifest(m, path))

	assert.NoFileExists(t, path+".tmp")
	loaded, err := models.LoadSendManifest(path)
	require.NoError(t, err)
	assert.True(t, loaded.IsFor("job-1", models.SendTarget{URL: "https://s3.example", Bucket: "b"}))
	assert.False(t, loaded.IsFor("job-1", models.SendTarget{URL: "https://s3.example", Bucket: "c"}))
}

func TestGetUploadManifestPath(t *testing.T) {
	assert.Equal(t, "/jobs/job-123/upload_manifest.json", models.GetUploadManifestPath("/jobs/job-123"))
	assert.Equal(t, "/jobs/job-123/transfer_manifest.json", models.GetTransferManifestPath("/jobs/job-123"))
}
