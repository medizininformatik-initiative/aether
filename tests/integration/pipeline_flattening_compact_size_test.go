package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// A Bundle entry with whitespace in the input counts, and goes to the
// flattener, as compact JSON.
func TestFlatteningStep_CountsCompactSizeOfIndentedResource(t *testing.T) {
	job, jobDir, inputDir := testhelpers.NewBatchingJob(t)
	indented, err := json.MarshalIndent(testhelpers.LinkedBundle(testhelpers.PaddedPatient(t, "1", 5000)), "      ", "    ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "bundle.ndjson"), append(indented, '\n'), 0o644))

	var received int
	fake := &servicestest.MockFlattener{
		FlattenFunc: func(_ models.ViewDefinition, resources []json.RawMessage) ([][]string, error) {
			for _, r := range resources {
				received += len(r)
			}
			return nil, nil
		},
	}
	testhelpers.InstallFakeFlattener(t, fake)

	var logBuf strings.Builder
	stopCapture := testhelpers.CaptureStdoutForTest(t)
	err = testhelpers.RunPipelineStep(models.StepFlattening, job, jobDir, lib.NewLoggerWithWriter(lib.LogLevelInfo, &logBuf))
	stopCapture()
	require.NoError(t, err)

	assert.Equal(t, 5000, received)
	assert.Contains(t, logBuf.String(), "total_bytes 5000 ")
}
