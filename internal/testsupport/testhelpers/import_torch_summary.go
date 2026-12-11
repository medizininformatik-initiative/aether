package testhelpers

import (
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

func ExtractionMock(summary *services.TORCHJobSummary, files ...models.FHIRDataFile) *servicestest.MockExtractor {
	return &servicestest.MockExtractor{
		SubmitFunc: func(string, []string) (string, error) { return "http://torch/fhir/__status/job-1", nil },
		PollFunc:   func(string, bool) ([]string, error) { return []string{"http://torch/out.ndjson"}, nil },
		DownloadFunc: func([]string, string, bool, bool, string) ([]models.FHIRDataFile, error) {
			return files, nil
		},
		SummaryFunc: func() *services.TORCHJobSummary { return summary },
	}
}
