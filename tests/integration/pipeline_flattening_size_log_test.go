package integration

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

const oversizedWarning = "Resource is larger than the batch budget of its group"

// logEntry returns the one log line that contains message, without its timestamp.
func logEntry(t *testing.T, logs, message string) string {
	t.Helper()
	line := testhelpers.LogLine(t, bytes.NewBufferString(logs), message)
	return line[strings.Index(line, "["):]
}

func TestFlatteningStep_LogsGroupSummary(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"a_bundle.ndjson": {testhelpers.LinkedBundle(testhelpers.PaddedPatient(t, "1", 1500))},
		"b_bundle.ndjson": {testhelpers.LinkedBundle(testhelpers.PaddedPatient(t, "2", 3000))},
	}, lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.Equal(t, "[INFO] Flattening group summary | [group_name Patient resource_count 2 total_bytes 4500"+
		" batch_count 1 largest_batch_bytes 4500 largest_resource Patient/2 largest_resource_bytes 3000]",
		logEntry(t, logs, "Flattening group summary"))
}

func TestFlatteningStep_LogsLargestBatchWhenItIsNotTheLast(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "1", 600_000),
			testhelpers.PaddedPatient(t, "2", 600_001),
			testhelpers.PaddedPatient(t, "3", 100_000),
		)},
	}, lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.Equal(t, "[INFO] Flattening group summary | [group_name Patient resource_count 3 total_bytes 1300001"+
		" batch_count 2 largest_batch_bytes 1200001 largest_resource Patient/2 largest_resource_bytes 600001]",
		logEntry(t, logs, "Flattening group summary"))
}

func TestFlatteningStep_WarnsAboutBundleEntryLargerThanBudget(t *testing.T) {
	bundle := testhelpers.MakeBundle("b1",
		testhelpers.PaddedPatient(t, "big", testhelpers.OneMiB+1), testhelpers.MakeProvenance("prov-big", "Patient/big", testhelpers.BatchingGroupID),
	)

	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{"bundle.ndjson": {bundle}}, lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.Equal(t, "[WARN] "+oversizedWarning+
		" | [group_name Patient resource Patient/big resource_bytes 1048577 budget_bytes 1048576]",
		logEntry(t, logs, oversizedWarning))
}

func TestFlatteningStep_LogsGroupSummaryWhenFlattenerFails(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(testhelpers.PaddedPatient(t, "1", 2000))},
	}, lib.LogLevelInfo, errors.New("out of memory"))

	require.Error(t, err)
	assert.Equal(t, "[INFO] Flattening group summary | [group_name Patient resource_count 1 total_bytes 2000"+
		" batch_count 1 largest_batch_bytes 2000 largest_resource Patient/1 largest_resource_bytes 2000]",
		logEntry(t, logs, "Flattening group summary"))
}

func histogramInputs(t *testing.T) map[string][]map[string]any {
	t.Helper()
	return map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "a", 999),
			testhelpers.PaddedPatient(t, "b", 1000),
			testhelpers.PaddedPatient(t, "c", 9999),
			testhelpers.PaddedPatient(t, "d", 100000),
			testhelpers.PaddedPatient(t, "e", 1000000),
		)},
	}
}

func TestFlatteningStep_LogsSizeHistogramAtDebugLevel(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, histogramInputs(t), lib.LogLevelDebug, nil)
	require.NoError(t, err)

	assert.Contains(t, logs, "[DEBUG] Flattening group resource sizes")
	assert.Contains(t, logs, "group_name Patient lt_1kb 1 lt_10kb 2 lt_100kb 0 lt_1mb 1 ge_1mb 1")
}

func TestFlatteningStep_OmitsSizeHistogramAtInfoLevel(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, histogramInputs(t), lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.NotContains(t, logs, "Flattening group resource sizes")
}

func TestFlatteningStep_NoWarningForResourceEqualToBudget(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(testhelpers.PaddedPatient(t, "edge", testhelpers.OneMiB))},
	}, lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.NotContains(t, logs, oversizedWarning)
}

func TestFlatteningStep_LogsFirstOfEqualLargestResources(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "1", 2000),
			testhelpers.PaddedPatient(t, "2", 2000),
		)},
	}, lib.LogLevelInfo, nil)
	require.NoError(t, err)

	assert.Contains(t, logs, "largest_resource Patient/1")
	assert.Contains(t, logs, "largest_resource_bytes 2000")
}

func TestFlatteningStep_SizeHistogramPutsBucketLimitInNextBucket(t *testing.T) {
	_, logs, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "a", 1000),
			testhelpers.PaddedPatient(t, "b", 10000),
			testhelpers.PaddedPatient(t, "c", 100000),
			testhelpers.PaddedPatient(t, "d", 1000000),
		)},
	}, lib.LogLevelDebug, nil)
	require.NoError(t, err)

	assert.Contains(t, logs, "group_name Patient lt_1kb 0 lt_10kb 1 lt_100kb 1 lt_1mb 1 ge_1mb 1")
}

func TestFlatteningStep_StopsAtFirstFailedFlushOfFullBatch(t *testing.T) {
	run, _, err := testhelpers.RunFlatteningWithOptions(t, map[string][]map[string]any{
		"bundle.ndjson": {testhelpers.LinkedBundle(
			testhelpers.PaddedPatient(t, "1", testhelpers.OneMiB),
			testhelpers.PaddedPatient(t, "2", testhelpers.OneMiB),
		)},
	}, lib.LogLevelInfo, errors.New("out of memory"))

	require.ErrorContains(t, err, "out of memory")
	assert.Equal(t, []int{1}, run.Batches)
}
