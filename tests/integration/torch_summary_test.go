package integration

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

const summaryValueObject = `{"Num-Cohort-Patients":1250,"Num-Final-Patients":830,"Cohort-Query-Duration-Ms":12,"Patient-Exclusions":{"CONSENT_FETCH":412,"DIRECT_LOAD":5,"CASCADING_DELETE":3}}`

func summaryResponse(extensionURL, valueObject string) string {
	return `{"requiresAccessToken":false,"output":[{"type":"NDJSON Bundle","url":"http://fileserver/job/batch-1.ndjson"}],` +
		`"extension":[{"url":"https://torch.mii.de/fhir/StructureDefinition/torch-job","valueString":"x"},` +
		`{"url":"` + extensionURL + `","valueUrl":"http://fileserver/job/reports/job-summary.json","valueObject":` + valueObject + `}]}`
}

func pollTORCHWithBody(t *testing.T, body string) (services.PollResult, error) {
	t.Helper()
	return pollTORCHWithBodyAndLogger(t, body, testhelpers.QuietLogger())
}

func newSummaryTestClient(baseURL string, logger *lib.Logger) *services.TORCHClient {
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1}, models.TLSConfig{}, logger)
	return services.NewTORCHClient(models.TORCHConfig{
		BaseURL:            baseURL,
		ExtractionTimeout:  time.Minute,
		PollingInterval:    10 * time.Millisecond,
		MaxPollingInterval: 50 * time.Millisecond,
	}, httpClient, logger)
}

func pollTORCHWithBodyAndLogger(t *testing.T, body string, logger *lib.Logger) (services.PollResult, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := newSummaryTestClient(server.URL, logger)
	return client.PollExtractionStatus(server.URL+"/fhir/__status/job-1", false, nil)
}

func TestTORCHClient_JobSummary_ParsedFromCompletedPoll(t *testing.T) {
	result, err := pollTORCHWithBody(t, summaryResponse("torch-job-diagnostics-summary", summaryValueObject))

	require.NoError(t, err)
	assert.Len(t, result.FileURLs, 1)
	summary := result.Summary
	require.NotNil(t, summary)
	assert.Equal(t, new(1250), summary.CohortPatients)
	assert.Equal(t, new(830), summary.FinalPatients)
	assert.Equal(t, map[string]int{"CONSENT_FETCH": 412, "DIRECT_LOAD": 5, "CASCADING_DELETE": 3}, summary.PatientExclusions)
	assert.JSONEq(t, summaryValueObject, string(summary.Raw))
}

func TestTORCHClient_JobSummary_NilWithoutExtension(t *testing.T) {
	result, err := pollTORCHWithBody(t, `{"requiresAccessToken":false,"output":[{"type":"NDJSON Bundle","url":"http://fileserver/job/batch-1.ndjson"}]}`)

	require.NoError(t, err)
	assert.Len(t, result.FileURLs, 1)
	assert.Nil(t, result.Summary)
}

func TestTORCHClient_JobSummary_AcceptsURLWithSuffix(t *testing.T) {
	result, err := pollTORCHWithBody(t, summaryResponse("https://torch.mii.de/fhir/StructureDefinition/torch-job-diagnostics-summary", summaryValueObject))

	require.NoError(t, err)
	summary := result.Summary
	require.NotNil(t, summary)
	assert.Equal(t, new(830), summary.FinalPatients)
}

func TestTORCHClient_JobSummary_NilWhenPollFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fhir/__status/job-2" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(summaryResponse("torch-job-diagnostics-summary", summaryValueObject)))
	}))
	t.Cleanup(server.Close)
	logger := testhelpers.QuietLogger()
	client := newSummaryTestClient(server.URL, logger)
	first, err := client.PollExtractionStatus(server.URL+"/fhir/__status/job-1", false, nil)
	require.NoError(t, err)
	require.NotNil(t, first.Summary)

	result, err := client.PollExtractionStatus(server.URL+"/fhir/__status/job-2", false, nil)
	require.Error(t, err)
	assert.Nil(t, result.Summary)
}

func TestTORCHClient_JobSummary_MissingCountsStayNil(t *testing.T) {
	result, err := pollTORCHWithBody(t, summaryResponse("torch-job-diagnostics-summary", `{"Patient-Exclusions":{}}`))

	require.NoError(t, err)
	summary := result.Summary
	require.NotNil(t, summary)
	assert.Nil(t, summary.CohortPatients)
	assert.Nil(t, summary.FinalPatients)
}

func TestTORCHClient_JobSummary_NullValueObjectGivesNil(t *testing.T) {
	result, err := pollTORCHWithBody(t, summaryResponse("torch-job-diagnostics-summary", `null`))

	require.NoError(t, err)
	assert.Nil(t, result.Summary)
}

func TestTORCHClient_JobSummary_MalformedValueObjectGivesNilAndWarns(t *testing.T) {
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)

	result, err := pollTORCHWithBodyAndLogger(t, summaryResponse("torch-job-diagnostics-summary", `{"Num-Final-Patients":"830"}`), logger)

	require.NoError(t, err)
	assert.Len(t, result.FileURLs, 1)
	assert.Nil(t, result.Summary)
	assert.Contains(t, logs.String(), "TORCH summary cannot be read")
}

func TestTORCHClient_JobSummary_ExtensionWithoutValueObjectDoesNotWarn(t *testing.T) {
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)
	body := `{"requiresAccessToken":false,"output":[{"type":"NDJSON Bundle","url":"http://fileserver/job/batch-1.ndjson"}],` +
		`"extension":[{"url":"torch-job-diagnostics-summary","valueUrl":"http://fileserver/job/reports/job-summary.json"}]}`

	result, err := pollTORCHWithBodyAndLogger(t, body, logger)

	require.NoError(t, err)
	assert.Nil(t, result.Summary)
	assert.NotContains(t, logs.String(), "TORCH summary cannot be read")
}

func TestTORCHClient_JobSummary_MissingSummaryDoesNotWarn(t *testing.T) {
	var logs bytes.Buffer
	logger := lib.NewLoggerWithWriter(lib.LogLevelDebug, &logs)

	result, err := pollTORCHWithBodyAndLogger(t, `{"requiresAccessToken":false,"output":[{"type":"NDJSON Bundle","url":"http://fileserver/job/batch-1.ndjson"}]}`, logger)

	require.NoError(t, err)
	assert.Nil(t, result.Summary)
	assert.NotContains(t, logs.String(), "TORCH summary cannot be read")
}

func TestTORCHJobSummary_ExcludedText(t *testing.T) {
	tests := map[string]struct {
		exclusions map[string]int
		want       string
	}{
		"known stages in pipeline order": {
			exclusions: map[string]int{"CASCADING_DELETE": 3, "CONSENT_FETCH": 412, "DIRECT_LOAD": 5},
			want:       "CONSENT_FETCH 412, DIRECT_LOAD 5, CASCADING_DELETE 3",
		},
		"only present known stages": {
			exclusions: map[string]int{"DIRECT_LOAD": 5},
			want:       "DIRECT_LOAD 5",
		},
		"unknown keys follow sorted": {
			exclusions: map[string]int{"ZED": 1, "DIRECT_LOAD": 5, "ALPHA": 2},
			want:       "DIRECT_LOAD 5, ALPHA 2, ZED 1",
		},
		"all batch stages follow the TORCH pipeline order": {
			exclusions: map[string]int{"COPY_REDACT": 1, "CASCADING_DELETE": 2, "REFERENCE_RESOLVE": 3, "DIRECT_LOAD": 4, "CONSENT_FETCH": 5, "ALPHA": 6},
			want:       "CONSENT_FETCH 5, DIRECT_LOAD 4, REFERENCE_RESOLVE 3, CASCADING_DELETE 2, COPY_REDACT 1, ALPHA 6",
		},
		"zero stages are left out": {
			exclusions: map[string]int{"CONSENT_FETCH": 0, "DIRECT_LOAD": 5, "CASCADING_DELETE": 0},
			want:       "DIRECT_LOAD 5",
		},
		"all stages zero": {exclusions: map[string]int{"CONSENT_FETCH": 0, "DIRECT_LOAD": 0, "CASCADING_DELETE": 0}, want: "none"},
		"empty map":       {exclusions: map[string]int{}, want: "none"},
		"nil map":         {exclusions: nil, want: "none"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			summary := services.TORCHJobSummary{PatientExclusions: tc.exclusions}
			assert.Equal(t, tc.want, summary.ExcludedText())
		})
	}
}

func TestCountPatientBundles_SkipsCoreFile(t *testing.T) {
	files := []models.FHIRDataFile{
		{FileName: "1.ndjson", LineCount: 10},
		{FileName: "core.ndjson", LineCount: 99},
		{FileName: "core.ndjson.zst", LineCount: 77},
		{FileName: "2.ndjson.zst", LineCount: 5},
	}

	assert.Equal(t, 15, services.CountPatientBundles(files))
	assert.Equal(t, 0, services.CountPatientBundles(nil))
}
