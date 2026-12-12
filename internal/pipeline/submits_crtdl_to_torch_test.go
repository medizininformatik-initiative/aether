package pipeline_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
)

func TestSubmitsCRTDLToTORCH(t *testing.T) {
	cases := []struct {
		name        string
		steps       []models.StepName
		inputSource string
		want        bool
	}{
		{"torch first without input", []models.StepName{models.StepTorchImport}, "", true},
		{"torch first with later steps", []models.StepName{models.StepTorchImport, models.StepDIMP}, "", true},
		{"torch first with TORCH result URL", []models.StepName{models.StepTorchImport}, "http://torch.example/fhir/extraction/job-1", false},
		{"torch first with TORCH result path URL", []models.StepName{models.StepTorchImport}, "https://torch.example/fhir/result/job-1", false},
		{"local import first", []models.StepName{models.StepLocalImport}, "", false},
		{"http import first", []models.StepName{models.StepHttpImport}, "http://example.org/data", false},
		{"local import before torch", []models.StepName{models.StepLocalImport, models.StepTorchImport}, "", false},
		{"no import step", []models.StepName{models.StepDIMP}, "", false},
		{"torch first with undetectable input", []models.StepName{models.StepTorchImport}, "no-such-path-zz9", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pipeline.SubmitsCRTDLToTORCH(tc.steps, tc.inputSource))
		})
	}
}
