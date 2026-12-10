//go:build unix

package cmd

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// A cohort file can be a pipe, for example from process substitution in the
// shell. A pipe gives its content one time only.
func TestRunPipelineStart_ReadsCohortFromPipeOneTime(t *testing.T) {
	startFlags(t, "", "", false)
	torch := newCohortTORCH(t)
	configPath, jobsDir := writeStartConfig(t, torchStartYAML(torch.server.URL))
	fifo := filepath.Join(t.TempDir(), "cohort.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	cohortFile = fifo
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = w.WriteString(cohortFileContent)
		_ = w.Close()
	}()

	result := make(chan error, 1)
	go func() { result <- runPipelineStart(pipelineStartCmd, []string{configPath, startCRTDLFixture}) }()

	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("pipeline start did not end: it reads the cohort pipe more than one time")
	}
	job := loadOnlyJob(t, jobsDir)
	assert.Equal(t, models.JobStatusCompleted, job.Status)
	bodies := torch.recorded()
	require.Len(t, bodies, 1)
	_, patients := patientParameters(t, bodies[0])
	assert.Equal(t, cohortFileIDs, patients)
}
