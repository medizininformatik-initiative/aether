package services

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

const torchSummaryExtensionURL = "torch-job-diagnostics-summary"

// TORCHJobSummary is the job diagnostics summary TORCH attaches to the status
// response of a completed extraction. Raw holds the summary object verbatim.
// A count is nil when the summary does not contain it.
type TORCHJobSummary struct {
	CohortPatients    *int            `json:"Num-Cohort-Patients"`
	FinalPatients     *int            `json:"Num-Final-Patients"`
	PatientExclusions map[string]int  `json:"Patient-Exclusions"`
	Raw               json.RawMessage `json:"-"`
}

// knownExclusionStages lists the patient exclusion stages in pipeline order.
var knownExclusionStages = []string{"CONSENT_FETCH", "DIRECT_LOAD", "CASCADING_DELETE"}

// ExcludedText renders the patient exclusions as "STAGE count" pairs. Known
// stages come first in pipeline order, other stages follow alphabetically.
// TORCH reports every stage, also with a count of 0. A stage with a count of 0
// does not show.
func (s TORCHJobSummary) ExcludedText() string {
	var stages []string
	for stage, count := range s.PatientExclusions {
		if count != 0 {
			stages = append(stages, stage)
		}
	}
	if len(stages) == 0 {
		return "none"
	}
	rank := func(stage string) int {
		if i := slices.Index(knownExclusionStages, stage); i >= 0 {
			return i
		}
		return len(knownExclusionStages)
	}
	slices.SortFunc(stages, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b))
	})
	parts := make([]string, len(stages))
	for i, stage := range stages {
		parts[i] = fmt.Sprintf("%s %d", stage, s.PatientExclusions[stage])
	}
	return strings.Join(parts, ", ")
}

// CountPatientBundles sums the patient bundles of the batch files. The core
// file holds shared resources, not patient bundles, so it does not count.
func CountPatientBundles(files []models.FHIRDataFile) int {
	total := 0
	for _, f := range files {
		if !lib.IsCoreFile(f.FileName) {
			total += f.LineCount
		}
	}
	return total
}

// SummaryReporter is the seam an Extractor implements when it keeps the job
// summary of the last completed poll.
type SummaryReporter interface {
	JobSummary() *TORCHJobSummary
}

var _ SummaryReporter = (*TORCHClient)(nil)

// JobSummary returns the summary of the last completed poll. It returns nil
// when the last poll failed or its response carried no usable summary.
func (c *TORCHClient) JobSummary() *TORCHJobSummary {
	return c.jobSummary
}

// parseJobSummary reads the summary extension from a status response body. It
// returns nil and no error when the extension or its value is missing or null, and an
// error when the extension is present but cannot be decoded.
func parseJobSummary(body []byte) (*TORCHJobSummary, error) {
	var response struct {
		Extension []fhirExtension `json:"extension"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode status response: %w", err)
	}
	for _, ext := range response.Extension {
		if ext.URL != torchSummaryExtensionURL && !strings.HasSuffix(ext.URL, "/"+torchSummaryExtensionURL) {
			continue
		}
		if len(ext.ValueObject) == 0 {
			return nil, nil
		}
		var summary *TORCHJobSummary
		if err := json.Unmarshal(ext.ValueObject, &summary); err != nil {
			return nil, fmt.Errorf("decode summary extension: %w", err)
		}
		if summary == nil {
			return nil, nil
		}
		summary.Raw = ext.ValueObject
		return summary, nil
	}
	return nil, nil
}
