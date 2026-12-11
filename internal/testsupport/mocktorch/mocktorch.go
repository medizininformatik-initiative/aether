// Package mocktorch is a small TORCH stand-in for tests and demos. It serves
// the bulk-data kick-off and status endpoints and, like TORCH with the
// torch-job-progress extension, batch progress on the Task API. Progress
// advances on each status poll, so the extraction duration is
// polls x polling_interval of the client.
package mocktorch

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

// Config controls the shape and speed of the simulated extraction.
type Config struct {
	CohortSize    int
	BatchSize     int
	PollsPerBatch int
	// DisableTaskAPI simulates a TORCH without the progress extension: the
	// Task route returns 404.
	DisableTaskAPI bool
}

type jobState struct {
	polls     int
	cancelled bool
	// patients are the patient IDs of the submit, without the prefix
	// "Patient/", as TORCH holds them in paramBatch.
	patients []string
}

// torchJobExtensionURL is the extension of the completion manifest that holds
// the job of TORCH, with the patient IDs of the submit.
const torchJobExtensionURL = "https://torch.mii.de/fhir/StructureDefinition/torch-job"

// Server simulates TORCH for one or more extraction jobs.
type Server struct {
	cfg    Config
	output string
	mu     sync.Mutex
	jobs   map[string]*jobState
	next   int
}

// New creates a mock TORCH with the given extraction shape.
func New(cfg Config) *Server {
	if cfg.PollsPerBatch < 1 {
		cfg.PollsPerBatch = 1
	}
	if cfg.BatchSize < 1 {
		cfg.BatchSize = 1
	}
	return &Server{cfg: cfg, output: buildOutput(cfg.CohortSize), jobs: map[string]*jobState{}}
}

// batchesTotal returns the number of batches for the configured cohort.
func (s *Server) batchesTotal() int {
	return (s.cfg.CohortSize + s.cfg.BatchSize - 1) / s.cfg.BatchSize
}

// Handler returns the HTTP handler that serves the TORCH API surface.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fhir/metadata", handleMetadata)
	mux.HandleFunc("/fhir/$extract-data", s.handleSubmit)
	mux.HandleFunc("/fhir/__status/", s.handleStatus)
	mux.HandleFunc("/fhir/Task/", s.handleTask)
	mux.HandleFunc("/output/", s.handleOutput)
	return mux
}

func handleMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/fhir+json")
	_, _ = w.Write([]byte(`{"resourceType":"CapabilityStatement","software":{"name":"Torch (mock)"}}`))
}

func (s *Server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	patients := submittedPatients(r.Body)
	s.mu.Lock()
	s.next++
	jobID := fmt.Sprintf("mock-job-%d", s.next)
	s.jobs[jobID] = &jobState{patients: patients}
	s.mu.Unlock()

	w.Header().Set("Content-Location", "http://"+r.Host+"/fhir/__status/"+jobID)
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	jobID := strings.TrimPrefix(r.URL.Path, "/fhir/__status/")

	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if job.cancelled {
		s.mu.Unlock()
		w.WriteHeader(http.StatusGone)
		return
	}
	job.polls++
	done := job.polls/s.cfg.PollsPerBatch >= s.batchesTotal()
	paramBatch, _ := json.Marshal(job.patients)
	s.mu.Unlock()

	if !done {
		w.Header().Set("Content-Type", "application/fhir+json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"resourceType":"OperationOutcome","issue":[{"severity":"information","code":"informational","diagnostics":"cohort Size: %d"}]}`, s.cfg.CohortSize)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"requiresAccessToken":false,"output":[{"type":"Patient","url":"http://%s/output/%s/patients.ndjson"}],`+
		`"extension":[{"url":"%s","valueObject":{"id":"%s","parameters":{"paramBatch":%s}}}]}`,
		r.Host, jobID, torchJobExtensionURL, jobID, paramBatch)
}

// submittedPatients returns the values of the patient parameters of a submit.
func submittedPatients(body io.Reader) []string {
	var request struct {
		Parameter []struct {
			Name        string `json:"name"`
			ValueString string `json:"valueString"`
		} `json:"parameter"`
	}
	_ = json.NewDecoder(body).Decode(&request)
	patients := []string{}
	for _, p := range request.Parameter {
		if p.Name == "patient" {
			patients = append(patients, strings.TrimPrefix(p.ValueString, "Patient/"))
		}
	}
	return patients
}

func (s *Server) handleTask(w http.ResponseWriter, r *http.Request) {
	if s.cfg.DisableTaskAPI {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	jobID := strings.TrimPrefix(r.URL.Path, "/fhir/Task/")
	if cancelled, found := strings.CutSuffix(jobID, "/$cancel"); found && r.Method == http.MethodPost {
		s.cancelJob(w, cancelled)
		return
	}

	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	polls := job.polls
	s.mu.Unlock()

	total := s.batchesTotal()
	completed := polls / s.cfg.PollsPerBatch
	if completed > total {
		completed = total
	}

	var active string
	if completed < total {
		// Map the position inside the current batch to one of the 5 stages.
		pollInBatch := polls % s.cfg.PollsPerBatch
		stage := services.TORCHBatchStages[pollInBatch*len(services.TORCHBatchStages)/s.cfg.PollsPerBatch]
		active = fmt.Sprintf(`,{"url":"activeBatch","extension":[{"url":"batchId","valueString":"batch-%d"},{"url":"stage","valueString":"%s"}]}`, completed+1, stage)
	}

	w.Header().Set("Content-Type", "application/fhir+json")
	_, _ = fmt.Fprintf(w, `{
		"resourceType": "Task", "id": "%s", "status": "in-progress",
		"extension": [{
			"url": "`+services.TORCHProgressExtensionURL+`",
			"extension": [
				{"url": "cohortSize", "valueInteger": %d},
				{"url": "batchSize", "valueInteger": %d},
				{"url": "batchesTotal", "valueInteger": %d},
				{"url": "batchesCompleted", "valueInteger": %d}%s
			]
		}]
	}`, jobID, s.cfg.CohortSize, s.cfg.BatchSize, total, completed, active)
}

func (s *Server) handleOutput(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/fhir+ndjson")
	// The download path probes availability with HEAD and requires a positive
	// Content-Length, so set it explicitly.
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(s.output)))
	_, _ = io.WriteString(w, s.output)
}

// buildOutput returns the NDJSON body that every output request serves.
func buildOutput(cohortSize int) string {
	var body strings.Builder
	for i := range cohortSize {
		fmt.Fprintf(&body, `{"resourceType":"Patient","id":"mock-patient-%d"}`+"\n", i+1)
	}
	return body.String()
}

// cancelJob marks the job as cancelled. As in TORCH, its status endpoint then
// answers 410 Gone.
func (s *Server) cancelJob(w http.ResponseWriter, jobID string) {
	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if ok {
		job.cancelled = true
	}
	s.mu.Unlock()

	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/fhir+json")
	_, _ = fmt.Fprintf(w, `{"resourceType":"Task","id":%q,"status":"cancelled"}`, jobID)
}
