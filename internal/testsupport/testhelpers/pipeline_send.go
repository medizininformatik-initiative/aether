package testhelpers

import "github.com/medizininformatik-initiative/aether/internal/models"

func CreateSendTestJob(serverURL, jobID, jobsDir string) *models.PipelineJob {
	return &models.PipelineJob{
		JobID:       jobID,
		InputSource: "/tmp/test",
		InputType:   models.InputTypeLocal,
		Status:      models.JobStatusInProgress,
		CurrentStep: string(models.StepSend),
		Config: models.ProjectConfig{
			Pipeline: models.PipelineConfig{
				EnabledSteps: []models.StepName{
					models.StepLocalImport,
					models.StepFlattening,
					models.StepSend,
				},
			},
			Services: models.ServiceConfig{
				Send: models.SendConfig{
					URL:    serverURL,
					SendAs: models.SendModeTransferLoad,
					Transfer: models.TransferConfig{
						ProjectIdentifier:      "TEST-PROJECT",
						OrganizationIdentifier: "test.hospital.de",
					},
				},
			},
			Retry:   FastRetryConfig(),
			JobsDir: jobsDir,
		},
		Steps: []models.PipelineStep{
			{Name: models.StepSend, Status: models.StepStatusPending},
		},
	}
}
