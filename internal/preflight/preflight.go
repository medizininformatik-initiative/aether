// Package preflight runs the checks that stop a defective run before a step
// does its work. Pipeline start, pipeline continue and job run use the same
// checks.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// Input describes one run of the preflight.
type Input struct {
	Config models.ProjectConfig
	// Steps are the steps that the run still has to do.
	Steps []models.StepName
	// CRTDLPath is the CRTDL file. It is empty when there is no CRTDL.
	CRTDLPath string
	// CRTDLPrepared is true when CRTDLPath is the prepared CRTDL in the job
	// directory. The enrichments are part of that file already.
	CRTDLPrepared bool
	// JobStatePath is the state file of an existing job. The job keeps the
	// config that it was created with in this file. It is empty for a new job.
	JobStatePath string
}

// Result holds what the checks learned. The caller logs the report.
type Result struct {
	// Lookup is nil when the lookup check did not run or the file was not
	// readable. It is also set when Run returns an error.
	Lookup *services.LookupFile
}

// ForStart gives the input for a new job: all enabled steps are still to do.
func ForStart(config models.ProjectConfig, crtdlPath string) Input {
	return Input{Config: config, Steps: config.Pipeline.EnabledSteps, CRTDLPath: crtdlPath}
}

// ForJob gives the input for an existing job: the steps of the job that are
// not completed. It uses the config of the job, not the config file, because
// the job runs with the config it was created with.
func ForJob(job models.PipelineJob) Input {
	var remaining []models.StepName
	for _, name := range job.Config.Pipeline.EnabledSteps {
		step, ok := models.GetStepByName(job, name)
		if ok && step.Status != models.StepStatusCompleted {
			remaining = append(remaining, name)
		}
	}
	return forJobSteps(job, remaining)
}

// ForStep gives the input for one step of an existing job. The step runs also
// when it is completed, so the status of the step does not matter.
func ForStep(job models.PipelineJob, step models.StepName) Input {
	return forJobSteps(job, []models.StepName{step})
}

func forJobSteps(job models.PipelineJob, steps []models.StepName) Input {
	return Input{
		Config:        job.Config,
		Steps:         steps,
		CRTDLPath:     job.CRTDLPath,
		CRTDLPrepared: pipeline.IsPreparedCRTDL(job),
		JobStatePath:  services.GetStateFilePath(job.Config.JobsDir, job.JobID),
	}
}

// LogLookupReport writes one INFO line with the version of the lookup file, if
// it has one. Then it writes one WARN line with the count per code. The
// locations can fill many kilobytes, so they go to DEBUG only.
func LogLookupReport(file *services.LookupFile, logger *lib.Logger) {
	if file == nil {
		return
	}
	if file.Version != "" {
		logger.Info("Lookup file version", "version", file.Version)
	}
	warnings := file.Warnings
	if len(warnings) == 0 {
		return
	}
	var counts []any
	for _, warning := range warnings {
		counts = append(counts, warning.Code, warning.Count)
	}
	logger.Warn("Lookup file has warning findings (use --verbose to see them)", counts...)
	for _, warning := range warnings {
		logger.Debug("Lookup file finding", "code", warning.Code, "locations", warning.Locations)
	}
}

// state is what the checks of one run share.
type state struct {
	in     Input
	result Result
	// crtdl is the CRTDL as the steps use it.
	crtdl *models.CRTDLDocument
	// transport carries the TLS settings to the flattener check.
	transport *http.Transport
}

// check is one preflight check.
type check struct {
	// steps are the steps that need the check. The check applies when one of
	// them is still to do. No steps means that every run needs the check.
	steps []models.StepName
	// when is an extra condition on the input. No condition means true.
	when func(Input) bool
	run  func(*state) error
}

// checks lists the checks in the order they run. To add a check, add an entry.
var checks = []check{
	{run: checkTLS},
	{steps: []models.StepName{models.StepFlattening}, run: checkLookupFile},
	{when: needsCRTDL, run: checkEffectiveCRTDL},
	{steps: []models.StepName{models.StepFlattening}, when: hasCRTDL, run: checkCRTDLAgainstLookup},
	{steps: []models.StepName{models.StepTorchImport}, run: checkTORCHServer},
	{steps: []models.StepName{models.StepDIMP}, run: checkDIMP},
	{steps: []models.StepName{models.StepValidation}, run: checkValidator},
	{steps: []models.StepName{models.StepSend}, when: sendsToFHIR, run: checkFHIRSendTarget},
	{steps: []models.StepName{models.StepSend}, when: sendsToS3, run: checkS3Bucket},
	{steps: []models.StepName{models.StepFlattening}, run: checkFlattener},
}

// Run runs the checks that the remaining steps need. It stops at the first
// failed check. It does not log.
func Run(in Input) (Result, error) {
	if len(in.Steps) == 0 {
		return Result{}, nil
	}
	s := &state{in: in}
	for _, c := range checks {
		if !c.applies(in) {
			continue
		}
		if err := c.run(s); err != nil {
			return s.result, err
		}
	}
	fmt.Println("✓ All required services are reachable")
	return s.result, nil
}

func (c check) applies(in Input) bool {
	if c.when != nil && !c.when(in) {
		return false
	}
	if len(c.steps) == 0 {
		return true
	}
	return anyStep(in.Steps, c.steps)
}

// anyStep reports whether steps contains one of wanted.
func anyStep(steps, wanted []models.StepName) bool {
	return slices.ContainsFunc(steps, func(step models.StepName) bool {
		return slices.Contains(wanted, step)
	})
}

// needsCRTDL reports whether the run has to check the CRTDL. A prepared CRTDL
// is only read by the steps that use it.
func needsCRTDL(in Input) bool {
	if in.CRTDLPath == "" {
		return false
	}
	if !in.CRTDLPrepared {
		return true
	}
	return anyStep(in.Steps, crtdlSteps)
}

func hasCRTDL(in Input) bool {
	return in.CRTDLPath != ""
}

// crtdlSteps are the steps that read the CRTDL.
var crtdlSteps = []models.StepName{models.StepTorchImport, models.StepFlattening}

// configAdvice tells the user where to correct a config value. An existing job
// does not read the config file again, thus the advice names the state file of
// the job.
func configAdvice(in Input, what string) string {
	if in.JobStatePath == "" {
		return "Correct " + what + " before you start the pipeline"
	}
	return fmt.Sprintf("Correct %s in the config of the job in %s, or start a new job", what, in.JobStatePath)
}

// crtdlCheckError wraps a CRTDL check error with the advice for the user. For
// an existing job, the advice names the CRTDL file of the job.
func crtdlCheckError(in Input, err error) error {
	if in.JobStatePath == "" {
		return fmt.Errorf("CRTDL check failed: %w\n\nCorrect the CRTDL file before you start the pipeline", err)
	}
	return fmt.Errorf("CRTDL check failed: %w\n\nCorrect the CRTDL file %s", err, in.CRTDLPath)
}

// checkEffectiveCRTDL builds the CRTDL as the steps will use it, with the
// enrichments applied, and verifies it. It writes no file. A prepared CRTDL
// has the enrichments already.
func checkEffectiveCRTDL(s *state) error {
	if s.in.CRTDLPrepared {
		return parsePreparedCRTDL(s)
	}
	doc, err := pipeline.EffectiveCRTDL(s.in.Config, s.in.CRTDLPath)
	if errors.Is(err, pipeline.ErrEnrichment) {
		return fmt.Errorf("%w\n\n%s", err, configAdvice(s.in, "services.crtdl_preprocessing"))
	}
	if err != nil {
		return crtdlCheckError(s.in, err)
	}
	s.crtdl = doc
	return nil
}

// parsePreparedCRTDL parses the prepared CRTDL only. It has the enrichments
// already, and a second enrichment would change it again.
func parsePreparedCRTDL(s *state) error {
	doc, err := services.ParseCRTDL(s.in.CRTDLPath)
	if err != nil {
		return crtdlCheckError(s.in, fmt.Errorf("failed to parse CRTDL: %w", err))
	}
	s.crtdl = doc
	return nil
}

// checkCRTDLAgainstLookup checks that the lookup file covers the CRTDL. It
// needs the lookup file that checkLookupFile loaded.
func checkCRTDLAgainstLookup(s *state) error {
	if s.result.Lookup == nil {
		return errors.New("CRTDL check against the lookup file failed: no lookup file is loaded")
	}
	return services.CheckCRTDLAgainstLookup(s.crtdl, s.result.Lookup.Tables)
}

// checkTLS builds the TLS transport that the service checks use. A CA
// certificate file that is missing or not valid stops the run here, so that no
// request fails later with an error that does not name the cause.
func checkTLS(s *state) error {
	transport, err := services.BuildTLSTransport(s.in.Config.TLS, lib.DefaultLogger)
	if err != nil {
		return fmt.Errorf("TLS configuration check failed: %w\n\n%s", err, configAdvice(s.in, "tls.ca_cert_path"))
	}
	s.transport = transport
	return nil
}

func sendsToS3(in Input) bool {
	return in.Config.Services.Send.SendAs == models.SendModeS3Upload
}

func sendsToFHIR(in Input) bool {
	return !sendsToS3(in)
}

func newCheckHTTPClient(config models.ProjectConfig) *services.HTTPClient {
	return services.NewHTTPClient(0, config.Retry, config.TLS, lib.DefaultLogger)
}

// serviceCheckError wraps the error of a service check with the advice for the
// user.
func serviceCheckError(in Input, err error, what string) error {
	return fmt.Errorf("%w\n\n%s", err, configAdvice(in, what))
}

// checkDIMP reads the CapabilityStatement of DIMP, so a wrong URL or wrong
// credentials stop the run before a resource is sent.
func checkDIMP(s *state) error {
	config := s.in.Config
	client := services.NewDIMPClient(config.Services.DIMP, nil, newCheckHTTPClient(config), lib.DefaultLogger)
	if err := client.Check(); err != nil {
		return serviceCheckError(s.in, err, "services.dimp.url and the DIMP credentials")
	}
	return nil
}

// checkValidator sends an empty Patient to the validation service.
func checkValidator(s *state) error {
	config := s.in.Config
	client := services.NewValidationClient(config.Services.Validation.URL, newCheckHTTPClient(config), lib.DefaultLogger)
	if err := client.Check(); err != nil {
		return serviceCheckError(s.in, err, "services.validation.url")
	}
	return nil
}

// checkFHIRSendTarget reads the CapabilityStatement of the FHIR server that
// receives the data.
func checkFHIRSendTarget(s *state) error {
	config := s.in.Config
	client := services.NewFHIRClient(config.Services.Send, newCheckHTTPClient(config), lib.DefaultLogger)
	if err := client.Check(); err != nil {
		return serviceCheckError(s.in, err, "services.send.url and the send credentials")
	}
	return nil
}

// checkS3Bucket asks the object store for the head of the bucket.
func checkS3Bucket(s *state) error {
	config := s.in.Config
	send := config.Services.Send
	uploader, err := services.NewAWSS3Uploader(send.S3, send.Auth, config.TLS, lib.DefaultLogger)
	if err != nil {
		return serviceCheckError(s.in, fmt.Errorf("S3 check failed: %w", err), "the services.send.s3 settings")
	}
	if err := uploader.Check(context.Background()); err != nil {
		return serviceCheckError(s.in, err, "the services.send.s3 settings")
	}
	return nil
}

// checkTORCHServer reads the TORCH CapabilityStatement, so a wrong base URL or
// wrong credentials stop the run before the extraction is submitted.
func checkTORCHServer(s *state) error {
	config := s.in.Config
	httpClient := services.NewHTTPClient(config.Services.TORCH.EffectiveRequestTimeout(), config.Retry, config.TLS, lib.DefaultLogger)
	torch := services.NewTORCHClient(config.Services.TORCH, httpClient, lib.DefaultLogger)
	if err := torch.CheckCapabilityStatement(); err != nil {
		return fmt.Errorf("%w\n\n%s", err, configAdvice(s.in, "services.torch.base_url and the TORCH credentials"))
	}
	return nil
}

// checkFlattener verifies that the flattener answers. The check needs an HTTP
// 2xx status from /fhir/metadata and a CapabilityStatement that declares $run.
func checkFlattener(s *state) error {
	config := s.in.Config
	if err := config.Services.Flattening.Validate(); err != nil {
		return fmt.Errorf("flattener check failed: %w\n\n%s", err, configAdvice(s.in, "the services.flattening settings"))
	}
	client := services.NewFlattenerClient(config.Services.Flattening, config.Retry, s.transport, lib.DefaultLogger)
	if err := client.HealthCheck(); err != nil {
		return fmt.Errorf("flattener check failed: %w\n\nEnsure that services.flattening.service_url (%s) points to a running fhir-flattener service",
			err, config.Services.Flattening.ServiceURL)
	}
	return nil
}

// checkLookupFile validates the flatten-lookup file, so a defective file stops
// the job before hours of extraction.
func checkLookupFile(s *state) error {
	path := s.in.Config.Services.Flattening.LookupPath
	file, err := services.LoadLookupFile(path)
	s.result.Lookup = file
	if err != nil {
		if s.in.JobStatePath != "" {
			return fmt.Errorf("lookup file check failed: %w\n\nCorrect the lookup file %s", err, path)
		}
		return fmt.Errorf("lookup file check failed: %w\n\nCorrect the file at services.flattening.lookup_path before you start the pipeline", err)
	}
	return nil
}
