package testhelpers

import (
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

func ExtractionMock(summary *services.TORCHJobSummary, files ...models.FHIRDataFile) *servicestest.MockExtractor {
	return &servicestest.MockExtractor{
		SubmitFunc: func(string, []string) (string, error) { return "http://torch/fhir/__status/job-1", nil },
		DownloadFunc: func([]string, string, bool, bool, string) ([]models.FHIRDataFile, error) {
			return files, nil
		},
		PollResult: services.PollResult{FileURLs: []string{"http://torch/out.ndjson"}, Summary: summary},
	}
}
