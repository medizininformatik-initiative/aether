package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/mocktorch"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// submitJob kicks off an extraction on the mock and returns the job id.
func submitJob(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	resp, err := http.Post(srv.URL+"/fhir/$extract-data", "application/fhir+json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	loc := resp.Header.Get("Content-Location")
	require.NotEmpty(t, loc)
	idx := strings.Index(loc, "/fhir/__status/")
	require.GreaterOrEqual(t, idx, 0, "Content-Location must point at the status route")
	return loc[idx+len("/fhir/__status/"):]
}

// taskProgress reads the torch-job-progress extension of the Task resource and
// returns its sub-extensions keyed by url.
func taskProgress(t *testing.T, srv *httptest.Server, jobID string) map[string]any {
	t.Helper()
	resp, err := http.Get(srv.URL + "/fhir/Task/" + jobID)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var task struct {
		Extension []struct {
			URL       string `json:"url"`
			Extension []struct {
				URL          string `json:"url"`
				ValueInteger *int   `json:"valueInteger"`
				ValueString  string `json:"valueString"`
			} `json:"extension"`
		} `json:"extension"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&task))
	require.Len(t, task.Extension, 1)

	out := map[string]any{}
	for _, e := range task.Extension[0].Extension {
		if e.ValueInteger != nil {
			out[e.URL] = *e.ValueInteger
		} else {
			out[e.URL] = e.ValueString
		}
	}
	return out
}

func newMock(t *testing.T, cfg mocktorch.Config) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(mocktorch.New(cfg).Handler())
	t.Cleanup(srv.Close)
	return srv
}

// A zero BatchSize and PollsPerBatch must fall back to 1 instead of dividing by
// zero, so each patient is its own batch and each poll completes one batch.
func TestMockTORCH_ZeroBatchSizeAndPollsFallBackToOne(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 3})
	jobID := submitJob(t, srv)

	progress := taskProgress(t, srv, jobID)
	assert.Equal(t, 1, progress["batchSize"])
	assert.Equal(t, 3, progress["batchesTotal"])
	assert.Equal(t, 0, progress["batchesCompleted"])

	resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusAccepted, resp.StatusCode)

	// One poll per batch: after a single status poll one batch is done.
	assert.Equal(t, 1, taskProgress(t, srv, jobID)["batchesCompleted"])
}

// Extra status polls after the extraction finished must not report more
// completed batches than exist, and no batch stays active.
func TestMockTORCH_CompletedBatchesClampedToTotal(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 2, BatchSize: 1, PollsPerBatch: 1})
	jobID := submitJob(t, srv)

	for i := 0; i < 5; i++ {
		resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}

	progress := taskProgress(t, srv, jobID)
	assert.Equal(t, 2, progress["batchesTotal"])
	assert.Equal(t, 2, progress["batchesCompleted"])
	assert.NotContains(t, progress, "activeBatch")
}

// A TORCH without the progress extension has no Task route, so the mock must
// answer 404 there for a job that exists.
func TestMockTORCH_DisabledTaskAPIIsNotFound(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1, DisableTaskAPI: true})
	jobID := submitJob(t, srv)

	resp, err := http.Get(srv.URL + "/fhir/Task/" + jobID)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// The completed status response points at an output file, and that file serves
// NDJSON, which the download path probes with a ranged GET.
func TestMockTORCH_OutputIsDownloadable(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 2, BatchSize: 2, PollsPerBatch: 1})
	jobID := submitJob(t, srv)

	resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var manifest struct {
		Output []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"output"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&manifest))
	require.Len(t, manifest.Output, 1)
	assert.Equal(t, "Patient", manifest.Output[0].Type)

	probeReq, err := http.NewRequest(http.MethodGet, manifest.Output[0].URL, nil)
	require.NoError(t, err)
	probeReq.Header.Set("Range", "bytes=0-0")
	probe, err := http.DefaultClient.Do(probeReq)
	require.NoError(t, err)
	require.NoError(t, probe.Body.Close())
	assert.Equal(t, http.StatusPartialContent, probe.StatusCode)
	assert.Equal(t, "application/fhir+ndjson", probe.Header.Get("Content-Type"))

	body, err := http.Get(manifest.Output[0].URL)
	require.NoError(t, err)
	defer func() { _ = body.Body.Close() }()
	data, err := io.ReadAll(body.Body)
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	assert.Len(t, lines, 2)
	assert.Contains(t, lines[0], `"id":"mock-patient-1"`)
}

// The output body has one patient for each member of the cohort, so the
// download agrees with the cohort size that the Task API reports.
func TestMockTORCH_OutputHasOnePatientForEachCohortMember(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 150, BatchSize: 150, PollsPerBatch: 1})
	jobID := submitJob(t, srv)

	resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)

	out, err := http.Get(srv.URL + "/output/" + jobID + "/patients.ndjson")
	require.NoError(t, err)
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(out.Body)
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	assert.Len(t, lines, 150)
	assert.Contains(t, lines[149], `"id":"mock-patient-150"`)
}

// pollStatus polls the status route once and returns the status code.
func pollStatus(t *testing.T, srv *httptest.Server, jobID string) int {
	t.Helper()
	resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode
}

// The extraction completes only after PollsPerBatch polls for each batch.
func TestMockTORCH_StatusCompletesAfterAllPollsOfAllBatches(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 2, BatchSize: 1, PollsPerBatch: 3})
	jobID := submitJob(t, srv)

	for poll := 1; poll < 6; poll++ {
		require.Equal(t, http.StatusAccepted, pollStatus(t, srv, jobID), "poll %d", poll)
	}
	assert.Equal(t, http.StatusOK, pollStatus(t, srv, jobID))
}

// A batch counts as completed only after PollsPerBatch polls.
func TestMockTORCH_TaskCountsOnlyFullBatchesAsCompleted(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 3, BatchSize: 1, PollsPerBatch: 2})
	jobID := submitJob(t, srv)

	want := []int{0, 0, 1, 1, 2}
	for poll, completed := range want {
		assert.Equal(t, completed, taskProgress(t, srv, jobID)["batchesCompleted"], "after %d polls", poll)
		pollStatus(t, srv, jobID)
	}
}

// activeBatch returns the batchId and stage of the activeBatch sub-extension
// of the Task resource.
func activeBatch(t *testing.T, srv *httptest.Server, jobID string) (string, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + "/fhir/Task/" + jobID)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	type extension struct {
		URL         string      `json:"url"`
		ValueString string      `json:"valueString"`
		Extension   []extension `json:"extension"`
	}
	var task struct {
		Extension []extension `json:"extension"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&task))
	require.Len(t, task.Extension, 1)

	for _, e := range task.Extension[0].Extension {
		if e.URL != "activeBatch" {
			continue
		}
		fields := map[string]string{}
		for _, f := range e.Extension {
			fields[f.URL] = f.ValueString
		}
		return fields["batchId"], fields["stage"]
	}
	require.Fail(t, "Task has no activeBatch")
	return "", ""
}

// With one poll for each stage, each poll moves the active batch to the next
// stage, and the next batch starts again at the first stage.
func TestMockTORCH_ActiveBatchMovesThroughTheStages(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 2, BatchSize: 1, PollsPerBatch: len(services.TORCHBatchStages)})
	jobID := submitJob(t, srv)

	for _, stage := range services.TORCHBatchStages {
		batchID, got := activeBatch(t, srv, jobID)
		assert.Equal(t, "batch-1", batchID)
		assert.Equal(t, string(stage), got)
		pollStatus(t, srv, jobID)
	}

	batchID, got := activeBatch(t, srv, jobID)
	assert.Equal(t, "batch-2", batchID)
	assert.Equal(t, string(services.TORCHBatchStages[0]), got)
}

func TestMockTORCH_SubmitRejectsNonPost(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1})

	resp, err := http.Get(srv.URL + "/fhir/$extract-data")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}

func TestMockTORCH_UnknownJobIsNotFound(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1})

	for _, path := range []string{"/fhir/__status/no-such-job", "/fhir/Task/no-such-job"} {
		resp, err := http.Get(srv.URL + path)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, "path %s", path)
	}
}

func TestMockTORCH_UnroutedPathIsNotFound(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1})

	resp, err := http.Get(srv.URL + "/not-a-torch-route")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestMockTORCH_PassesCapabilityStatementCheck(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1})
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelInfo, &logs)
	client := testhelpers.CapabilityClient(models.TORCHConfig{BaseURL: srv.URL}, logger)

	require.NoError(t, client.CheckCapabilityStatement())
	assert.NotContains(t, logs.String(), "WARN")
}

func TestMockTORCH_CancelledJobIsGone(t *testing.T) {
	srv := newMock(t, mocktorch.Config{})
	jobID := submitJob(t, srv)

	cancel, err := http.Post(srv.URL+"/fhir/Task/"+jobID+"/$cancel", "application/fhir+json", nil)
	require.NoError(t, err)
	_ = cancel.Body.Close()
	status, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	_ = status.Body.Close()

	assert.Equal(t, http.StatusOK, cancel.StatusCode)
	assert.Equal(t, http.StatusGone, status.StatusCode)
}

func TestMockTORCH_CancelUnknownJobIsNotFound(t *testing.T) {
	srv := newMock(t, mocktorch.Config{})

	resp, err := http.Post(srv.URL+"/fhir/Task/no-such-job/$cancel", "application/fhir+json", nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// manifestParamBatch polls the job until it completes and returns the
// paramBatch of the torch-job extension of the completion manifest.
func manifestParamBatch(t *testing.T, srv *httptest.Server, jobID string) []string {
	t.Helper()
	resp, err := http.Get(srv.URL + "/fhir/__status/" + jobID)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var manifest struct {
		Extension []struct {
			URL         string `json:"url"`
			ValueObject struct {
				Parameters struct {
					ParamBatch []string `json:"paramBatch"`
				} `json:"parameters"`
			} `json:"valueObject"`
		} `json:"extension"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&manifest))
	require.Len(t, manifest.Extension, 1)
	assert.Equal(t, "https://torch.mii.de/fhir/StructureDefinition/torch-job", manifest.Extension[0].URL)
	return manifest.Extension[0].ValueObject.Parameters.ParamBatch
}

func TestMockTORCH_ManifestHoldsBarePatientIDsOfSubmit(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1, BatchSize: 1, PollsPerBatch: 1})
	body := `{"resourceType":"Parameters","parameter":[{"name":"crtdl","valueBase64Binary":"e30="},` +
		`{"name":"patient","valueString":"pat-1"},{"name":"patient","valueString":"Patient/pat-2"}]}`
	resp, err := http.Post(srv.URL+"/fhir/$extract-data", "application/fhir+json", strings.NewReader(body))
	require.NoError(t, err)
	_ = resp.Body.Close()
	loc := resp.Header.Get("Content-Location")
	jobID := loc[strings.Index(loc, "/fhir/__status/")+len("/fhir/__status/"):]

	assert.Equal(t, []string{"pat-1", "pat-2"}, manifestParamBatch(t, srv, jobID))
}

func TestMockTORCH_ManifestWithoutCohortHasEmptyParamBatch(t *testing.T) {
	srv := newMock(t, mocktorch.Config{CohortSize: 1, BatchSize: 1, PollsPerBatch: 1})
	jobID := submitJob(t, srv)

	assert.Empty(t, manifestParamBatch(t, srv, jobID))
}
