package models

// CanRunStep reports whether a step can run in the current job state. Every
// valid step except an import step needs one completed import step. When the
// step cannot run, the second result is the missing import placeholder.
func CanRunStep(job PipelineJob, stepName StepName) (bool, StepName) {
	if !IsValidStepName(stepName) || len(AcceptedInputTypes(stepName)) > 0 || importCompleted(job) {
		return true, ""
	}
	return false, importPlaceholder
}

// importPlaceholder names the prerequisite "any import step" in an error.
const importPlaceholder StepName = "import"

func importCompleted(job PipelineJob) bool {
	for _, name := range []StepName{StepTorchImport, StepLocalImport, StepHttpImport} {
		if step, found := GetStepByName(job, name); found && step.Status == StepStatusCompleted {
			return true
		}
	}
	return false
}
