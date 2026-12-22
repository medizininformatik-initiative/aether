// Package servicestest holds hand-written test doubles for the service-client
// seams defined in package services (Extractor, Flattener, ...). They live here,
// outside package services, so the doubles are not compiled into the production
// binary, yet — unlike _test.go helpers — remain importable from external test
// packages such as tests/integration.
package servicestest

import (
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// MockExtractor is a test double for services.Extractor. Unset funcs return zero values.
type MockExtractor struct {
	SubmitFunc func(crtdlPath string, patientIDs []string) (string, error)
	// PollFunc takes precedence over PollResult.
	PollFunc     func(extractionURL string, showProgress bool, onProgress func(services.TORCHProgress)) (services.PollResult, error)
	DownloadFunc func(fileURLs []string, destinationDir string, showProgress, compress bool, compressionLevel string) ([]models.FHIRDataFile, error)
	// PollResult is the result of PollExtractionStatus when PollFunc is nil.
	PollResult services.PollResult
	// MarkCohortJobCalls counts the calls of MarkCohortJob.
	MarkCohortJobCalls int
}

var (
	_ services.Extractor       = (*MockExtractor)(nil)
	_ services.CohortJobMarker = (*MockExtractor)(nil)
)

func (m *MockExtractor) MarkCohortJob() {
	m.MarkCohortJobCalls++
}

func (m *MockExtractor) SubmitExtraction(crtdlPath string, patientIDs []string) (string, error) {
	if m.SubmitFunc != nil {
		return m.SubmitFunc(crtdlPath, patientIDs)
	}
	return "", nil
}

func (m *MockExtractor) PollExtractionStatus(extractionURL string, showProgress bool, onProgress func(services.TORCHProgress)) (services.PollResult, error) {
	if m.PollFunc != nil {
		return m.PollFunc(extractionURL, showProgress, onProgress)
	}
	return m.PollResult, nil
}

func (m *MockExtractor) DownloadExtractionFiles(fileURLs []string, destinationDir string, showProgress, compress bool, compressionLevel string) ([]models.FHIRDataFile, error) {
	if m.DownloadFunc != nil {
		return m.DownloadFunc(fileURLs, destinationDir, showProgress, compress, compressionLevel)
	}
	return nil, nil
}
