package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// runFlatteningWithFake runs the flattening step for one Patient attribute
// group with a batch budget of 1 MiB. inputs maps an NDJSON file name to its
// resources. The fake flattener returns one row per resource.
func runFlatteningWithFake(t *testing.T, inputs map[string][]map[string]any) testhelpers.FlatteningRun {
	t.Helper()
	run, _, err := testhelpers.RunFlatteningWithOptions(t, inputs, lib.LogLevelInfo, nil)
	require.NoError(t, err)
	return run
}

func TestFlatteningStep_CountsFilesWritten(t *testing.T) {
	bundle := testhelpers.MakeBundle("b1",
		testhelpers.BatchingPatient("1"), testhelpers.MakeProvenance("prov-1", "Patient/1", testhelpers.BatchingGroupID),
		testhelpers.BatchingPatient("2"), testhelpers.MakeProvenance("prov-2", "Patient/2", testhelpers.BatchingGroupID),
	)

	run := runFlatteningWithFake(t, map[string][]map[string]any{"bundle.ndjson": {bundle}})

	assert.Equal(t, 1, run.Step.FilesProcessed)
}

func TestFlatteningStep_SkipsResourcesOutsideBundles(t *testing.T) {
	bundle := testhelpers.MakeBundle("b1",
		testhelpers.BatchingPatient("1"), testhelpers.MakeProvenance("prov-1", "Patient/1", testhelpers.BatchingGroupID),
		testhelpers.MakeProvenance("prov-2", "Patient/2", testhelpers.BatchingGroupID),
	)

	run := runFlatteningWithFake(t, map[string][]map[string]any{"input.ndjson": {bundle, testhelpers.BatchingPatient("2")}})

	assert.Contains(t, run.Stdout, "✓ Patient (1 resources →")
}

func TestFlatteningStep_BundleEntriesFlushWhenBatchReachesBudget(t *testing.T) {
	bundle := testhelpers.MakeBundle("b1",
		testhelpers.PaddedPatient(t, "1", testhelpers.OneMiB/2), testhelpers.MakeProvenance("prov-1", "Patient/1", testhelpers.BatchingGroupID),
		testhelpers.PaddedPatient(t, "2", testhelpers.OneMiB/2), testhelpers.MakeProvenance("prov-2", "Patient/2", testhelpers.BatchingGroupID),
		testhelpers.BatchingPatient("3"), testhelpers.MakeProvenance("prov-3", "Patient/3", testhelpers.BatchingGroupID),
	)

	run := runFlatteningWithFake(t, map[string][]map[string]any{"bundle.ndjson": {bundle}})

	assert.Equal(t, []int{2, 1}, run.Batches)
}

func TestFlatteningStep_SkipsMalformedBundleEntriesAndKeepsTheOthers(t *testing.T) {
	bundle := testhelpers.MakeBundle("b1",
		testhelpers.BatchingPatient("1"), testhelpers.MakeProvenance("prov-1", "Patient/1", testhelpers.BatchingGroupID),
		testhelpers.BatchingPatient("2"), testhelpers.MakeProvenance("prov-2", "Patient/2", testhelpers.BatchingGroupID),
	)
	bundle["entry"] = append([]any{"not an entry", map[string]any{"resource": "not a resource"}},
		bundle["entry"].([]any)...)

	run := runFlatteningWithFake(t, map[string][]map[string]any{"bundle.ndjson": {bundle}})

	assert.Equal(t, []int{2}, run.Batches)
}

func TestFlatteningStep_SkipsBundleEntryWithNonStringID(t *testing.T) {
	bundle := testhelpers.LinkedBundle(testhelpers.BatchingPatient("1"))
	bundle["entry"] = append([]any{map[string]any{"resource": map[string]any{"resourceType": "Patient", "id": 123}}},
		bundle["entry"].([]any)...)

	run := runFlatteningWithFake(t, map[string][]map[string]any{"bundle.ndjson": {bundle}})

	assert.Equal(t, []int{1}, run.Batches)
}

func TestFlatteningStep_FailsOnTopLevelValueThatIsNotAnObject(t *testing.T) {
	testhelpers.InstallFakeFlattener(t, &servicestest.MockFlattener{})
	job, jobDir, inputDir := testhelpers.NewBatchingJob(t)
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "input.ndjson"), []byte(`"not a resource"`+"\n"), 0o644))

	stopCapture := testhelpers.CaptureStdoutForTest(t)
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, lib.NewLogger(lib.LogLevelError))
	stopCapture()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load input.ndjson")
}

func TestFlatteningStep_SendsBundleEntryResourcesWithoutProvenance(t *testing.T) {
	var sent []json.RawMessage
	testhelpers.InstallFakeFlattener(t, &servicestest.MockFlattener{
		FlattenFunc: func(_ models.ViewDefinition, resources []json.RawMessage) ([][]string, error) {
			sent = append(sent, resources...)
			return nil, nil
		},
	})
	job, jobDir, inputDir := testhelpers.NewBatchingJob(t)
	patient := testhelpers.BatchingPatient("1")
	testhelpers.WriteTestNDJSON(t, filepath.Join(inputDir, "bundle.ndjson"), []map[string]any{
		testhelpers.MakeBundle("b1", patient, testhelpers.MakeProvenance("prov-1", "Patient/1", testhelpers.BatchingGroupID)),
	})

	stopCapture := testhelpers.CaptureStdoutForTest(t)
	err := testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, lib.NewLogger(lib.LogLevelError))
	stopCapture()
	require.NoError(t, err)

	want, err := json.Marshal(patient)
	require.NoError(t, err)
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

func TestFlatteningStep_BundleEntriesBelowBudgetStayInOneBatch(t *testing.T) {
	run := runFlatteningWithFake(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "1", testhelpers.OneMiB/2),
			testhelpers.PaddedPatient(t, "2", testhelpers.OneMiB/2-1),
			testhelpers.BatchingPatient("3"),
		)},
	})

	assert.Equal(t, []int{3}, run.Batches)
}
