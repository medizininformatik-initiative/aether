package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// useExtractor makes the TORCH import step use fake as its TORCH client.
func useExtractor(t *testing.T, fake services.Extractor) {
	t.Helper()
	pipeline.SetExtractorFactoryForTesting(func(models.TORCHConfig, *services.HTTPClient, *lib.Logger) services.Extractor {
		return fake
	})
	t.Cleanup(pipeline.ResetExtractorFactory)
}

// cohortImportJob returns a TORCH import job whose cohort copy has the given
// content. A job without cohort content has no cohort copy.
func cohortImportJob(t *testing.T, cohortContent string) *models.PipelineJob {
	t.Helper()
	job := testhelpers.NewImportJob(t, models.StepTorchImport, models.InputTypeCRTDL, "")
	jobDir := filepath.Join(job.Config.JobsDir, job.JobID)
	require.NoError(t, os.MkdirAll(jobDir, 0o755))
	job.CRTDLPath = filepath.Join(t.TempDir(), "crtdl.json")
	require.NoError(t, os.WriteFile(job.CRTDLPath, []byte(`{"resourceType":"Parameters"}`), 0o644))
	if cohortContent != "" {
		job.CohortPath = filepath.Join(jobDir, "cohort.txt")
		require.NoError(t, os.WriteFile(job.CohortPath, []byte(cohortContent), 0o600))
	}
	return job
}

// runCohortTORCHImport runs the TORCH import step with fake for a job whose
// cohort copy has the given content. damage, when set, changes the copy
// before the step runs. It returns the console log and the step error.
func runCohortTORCHImport(t *testing.T, fake services.Extractor, cohortContent string, damage func(cohortPath string)) (string, error) {
	t.Helper()
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)
	useExtractor(t, fake)
	job := cohortImportJob(t, cohortContent)
	if damage != nil {
		damage(job.CohortPath)
	}

	_, err := testhelpers.RunImportStep(job, logger, nil, false)
	return logs.String(), err
}

func TestImportStep_TorchExtraction_SubmitsPatientIDsOfJobCohort(t *testing.T) {
	var submitted [][]string
	fake := testhelpers.ExtractionMock(nil)
	fake.SubmitFunc = func(_ string, ids []string) (string, error) {
		submitted = append(submitted, ids)
		return "http://torch/fhir/__status/job-1", nil
	}

	logs, err := runCohortTORCHImport(t, fake, "pat-alpha-7f3\nPatient/pat-bravo-9c1\n", nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{{"pat-alpha-7f3", "Patient/pat-bravo-9c1"}}, submitted)
	assert.NotContains(t, logs, "pat-alpha-7f3")
	assert.NotContains(t, logs, "pat-bravo-9c1")
}

func TestImportStep_TorchExtraction_WithoutCohortSubmitsNoPatientIDs(t *testing.T) {
	var submitted [][]string
	fake := testhelpers.ExtractionMock(nil)
	fake.SubmitFunc = func(_ string, ids []string) (string, error) {
		submitted = append(submitted, ids)
		return "http://torch/fhir/__status/job-1", nil
	}

	_, err := runCohortTORCHImport(t, fake, "", nil)

	require.NoError(t, err)
	require.Len(t, submitted, 1)
	assert.Empty(t, submitted[0])
	assert.Zero(t, fake.MarkCohortJobCalls)
}

func TestImportStep_TorchExtraction_ResubmitAfterDeadHandleSendsSameIDs(t *testing.T) {
	var submitted [][]string
	polls := 0
	fake := testhelpers.ExtractionMock(nil)
	fake.SubmitFunc = func(_ string, ids []string) (string, error) {
		submitted = append(submitted, ids)
		return "http://torch/fhir/__status/job-1", nil
	}
	fake.PollFunc = func(string, bool, func(services.TORCHProgress)) (services.PollResult, error) {
		polls++
		if polls == 1 {
			return services.PollResult{}, services.ErrHandleDead
		}
		return services.PollResult{}, nil
	}

	_, err := runCohortTORCHImport(t, fake, "pat-alpha-7f3\npat-bravo-9c1\n", nil)

	require.NoError(t, err)
	want := []string{"pat-alpha-7f3", "pat-bravo-9c1"}
	assert.Equal(t, [][]string{want, want}, submitted)
}

func TestImportStep_TorchExtraction_FailsClosedWhenCohortCopyIsUnusable(t *testing.T) {
	cases := map[string]func(path string){
		"copy deleted":     func(path string) { require.NoError(t, os.Remove(path)) },
		"copy invalid":     func(path string) { require.NoError(t, os.WriteFile(path, []byte("not an id zz9\n"), 0o600)) },
		"copy without IDs": func(path string) { require.NoError(t, os.WriteFile(path, []byte("\n\n"), 0o600)) },
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			submits := 0
			fake := testhelpers.ExtractionMock(nil)
			fake.SubmitFunc = func(string, []string) (string, error) {
				submits++
				return "http://torch/fhir/__status/job-1", nil
			}

			_, err := runCohortTORCHImport(t, fake, "pat-alpha-7f3\n", damage)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to read the cohort of the job: ")
			assert.Equal(t, 0, submits)
		})
	}
}

// plainExtractor satisfies only services.Extractor, thus it cannot hide the
// patient IDs that TORCH returns. It counts the calls.
type plainExtractor struct {
	submits, polls, downloads int
}

func (p *plainExtractor) SubmitExtraction(string, []string) (string, error) {
	p.submits++
	return "http://torch/fhir/__status/job-1", nil
}

func (p *plainExtractor) PollExtractionStatus(string, bool, func(services.TORCHProgress)) (services.PollResult, error) {
	p.polls++
	return services.PollResult{FileURLs: []string{"http://torch/out.ndjson"}}, nil
}

func (p *plainExtractor) DownloadExtractionFiles([]string, string, bool, bool, string) ([]models.FHIRDataFile, error) {
	p.downloads++
	return nil, nil
}

func TestImportStep_TorchExtraction_CohortJobFailsWithClientThatCannotHidePatientIDs(t *testing.T) {
	cases := map[string]func(job *models.PipelineJob){
		"job without job handle": func(*models.PipelineJob) {},
		"job with job handle": func(job *models.PipelineJob) {
			job.TORCHJobID = "job-1"
			job.TORCHExtractionURL = "http://torch/fhir/__status/job-1"
		},
	}
	for name, setHandle := range cases {
		t.Run(name, func(t *testing.T) {
			fake := &plainExtractor{}
			useExtractor(t, fake)
			job := cohortImportJob(t, "pat-alpha-7f3\npat-bravo-9c1\n")
			setHandle(job)
			var logs bytes.Buffer

			_, err := testhelpers.RunImportStep(job, lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs), nil, false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "TORCH client cannot hide patient IDs")
			for _, id := range []string{"pat-alpha-7f3", "pat-bravo-9c1"} {
				assert.NotContains(t, err.Error(), id)
				assert.NotContains(t, logs.String(), id)
			}
			assert.Zero(t, fake.submits)
			assert.Zero(t, fake.polls)
			assert.Zero(t, fake.downloads)
		})
	}
}

func TestImportStep_TorchExtraction_JobWithoutCohortRunsWithClientThatCannotHidePatientIDs(t *testing.T) {
	fake := &plainExtractor{}

	_, err := runCohortTORCHImport(t, fake, "", nil)

	require.NoError(t, err)
	assert.Equal(t, 1, fake.submits)
	assert.Equal(t, 1, fake.polls)
}

func TestImportStep_TorchExtraction_MarksClientOfCohortJobBeforeSubmit(t *testing.T) {
	fake := testhelpers.ExtractionMock(nil)
	marksAtSubmit := -1
	fake.SubmitFunc = func(string, []string) (string, error) {
		marksAtSubmit = fake.MarkCohortJobCalls
		return "http://torch/fhir/__status/job-1", nil
	}

	_, err := runCohortTORCHImport(t, fake, "pat-alpha-7f3\n", nil)

	require.NoError(t, err)
	assert.Equal(t, 1, fake.MarkCohortJobCalls)
	assert.Equal(t, 1, marksAtSubmit)
}
