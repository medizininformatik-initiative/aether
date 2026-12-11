package testhelpers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

const (
	BatchingProfileURL = "https://example.com/Patient"
	BatchingGroupID    = "group-patient"
	OneMiB             = 1024 * 1024
)

// FlatteningRun is the observable result of one flattening step Run.
type FlatteningRun struct {
	Batches []int // resource count of each flattener call, in call order
	Step    models.PipelineStep
	Stdout  string
}

// RunFlatteningWithOptions is runFlatteningWithFake with a log level and an
// optional error that the fake flattener returns on every call. It returns the
// captured log text and the step error instead of requiring success.
func RunFlatteningWithOptions(t *testing.T, inputs map[string][]map[string]any, level lib.LogLevel, flattenErr error) (FlatteningRun, string, error) {
	t.Helper()
	var run FlatteningRun
	fake := &servicestest.MockFlattener{
		FlattenFunc: func(_ models.ViewDefinition, resources []json.RawMessage) ([][]string, error) {
			run.Batches = append(run.Batches, len(resources))
			if flattenErr != nil {
				return nil, flattenErr
			}
			rows := make([][]string, len(resources))
			for i, r := range resources {
				var res struct {
					ID string `json:"id"`
				}
				require.NoError(t, json.Unmarshal(r, &res))
				rows[i] = []string{res.ID}
			}
			return rows, nil
		},
	}
	InstallFakeFlattener(t, fake)

	job, jobDir, inputDir := NewBatchingJob(t)
	for name, resources := range inputs {
		WriteTestNDJSON(t, filepath.Join(inputDir, name), resources)
	}

	stopCapture := CaptureStdoutForTest(t)
	var logBuf strings.Builder
	err := RunPipelineStep(models.StepFlattening, job, jobDir, lib.NewLoggerWithWriter(level, &logBuf))
	run.Stdout = stopCapture()

	step, found := models.GetStepByName(*job, models.StepFlattening)
	require.True(t, found)
	run.Step = step
	return run, logBuf.String(), err
}

// NewBatchingJob prepares a flattening job for one Patient attribute group with
// a batch budget of 1 MiB. It returns the job, its directory and its import
// directory.
func NewBatchingJob(t *testing.T) (*models.PipelineJob, string, string) {
	t.Helper()
	tempDir := t.TempDir()
	jobDir := filepath.Join(tempDir, "jobs", "flatten-batching-job")
	inputDir := filepath.Join(jobDir, "import")
	require.NoError(t, os.MkdirAll(inputDir, 0755))

	crtdlPath := filepath.Join(tempDir, "crtdl.json")
	WriteTestCRTDL(t, crtdlPath, BatchingGroupID, "Patient", BatchingProfileURL)
	lookupPath := filepath.Join(tempDir, "lookup.json")
	WriteTestLookupTable(t, lookupPath, BatchingProfileURL, "Patient")

	job := CreateFlatteningTestJob("http://flattener.invalid", lookupPath, crtdlPath)
	job.Config.Services.Flattening.BatchSizeMB = 1
	return job, jobDir, inputDir
}

func BatchingPatient(id string) map[string]any {
	return map[string]any{
		"resourceType": "Patient",
		"id":           id,
		"meta":         map[string]any{"profile": []any{BatchingProfileURL}},
	}
}

// PaddedPatient returns a Patient whose JSON encoding is exactly size bytes.
func PaddedPatient(t *testing.T, id string, size int) map[string]any {
	t.Helper()
	p := BatchingPatient(id)
	p["padding"] = ""
	pad := size - len(MustMarshalJSON(p))
	require.GreaterOrEqual(t, pad, 0)
	p["padding"] = strings.Repeat("x", pad)
	require.Len(t, MustMarshalJSON(p), size)
	return p
}

// LinkedBundle puts each Patient in one Bundle, together with a Provenance
// that links it to the test group.
func LinkedBundle(patients ...map[string]any) map[string]any {
	entries := make([]map[string]any, 0, 2*len(patients))
	for _, p := range patients {
		id := p["id"].(string)
		entries = append(entries, p, MakeProvenance("prov-"+id, "Patient/"+id, BatchingGroupID))
	}
	return MakeBundle("linked", entries...)
}
