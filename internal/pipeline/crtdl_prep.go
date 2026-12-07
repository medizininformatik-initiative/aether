package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// PrepareCRTDL ensures every pipeline step uses the same effective CRTDL.
// When a CRTDL is attached to the job (via positional CRTDL input or --crtdl)
// it copies (or enriches) the file into the job directory and repoints
// job.CRTDLPath at the saved file. The call is a no-op when no CRTDL is
// attached and idempotent when CRTDLPath already lives in jobDir.
//
// With CRTDLPreprocessing enabled and at least one enrichment configured,
// the result is written as enriched-crtdl.json. Otherwise the original is
// copied verbatim as crtdl.json.
func PrepareCRTDL(job *models.PipelineJob, logger *lib.Logger) error {
	if job.CRTDLPath == "" {
		return nil
	}

	jobDir := services.GetJobDir(job.Config.JobsDir, job.JobID)
	if isPreparedCRTDLPath(job.CRTDLPath, jobDir) {
		logger.Debug("CRTDL already prepared, skipping", "path", job.CRTDLPath)
		return nil
	}

	preprocessing := job.Config.Services.CRTDLPreprocessing
	if !preprocessing.Enabled {
		return copyOriginalCRTDL(job, jobDir, logger)
	}

	logger.Info("CRTDL preprocessing enabled, enriching CRTDL", "source", job.CRTDLPath)

	enrichedDoc, enriched, err := enrichCRTDLFile(preprocessing, job.CRTDLPath)
	if err != nil {
		return err
	}
	if !enriched {
		logger.Warn("CRTDL preprocessing enabled but no enrichments configured")
		return copyOriginalCRTDL(job, jobDir, logger)
	}

	logger.Info("CRTDL enriched successfully",
		"enriched_groups", len(enrichedDoc.DataExtraction.AttributeGroups))

	enrichedContent, err := serializeVerifiedCRTDL(enrichedDoc)
	if err != nil {
		return err
	}

	return saveCRTDL(job, jobDir, "enriched-crtdl.json", enrichedContent, logger)
}

// IsPreparedCRTDL reports whether the CRTDL of the job is the prepared CRTDL in
// the job directory.
func IsPreparedCRTDL(job models.PipelineJob) bool {
	jobDir := services.GetJobDir(job.Config.JobsDir, job.JobID)
	return isPreparedCRTDLPath(job.CRTDLPath, jobDir)
}

// serializeVerifiedCRTDL serializes an enriched document. Enrichment builds a
// document that the check at pipeline start never saw, so the function verifies
// it before it becomes the CRTDL that all later steps use.
func serializeVerifiedCRTDL(doc *models.CRTDLDocument) ([]byte, error) {
	content, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to serialize enriched CRTDL: %w", err)
	}
	if err := services.VerifyCRTDLBytes(content); err != nil {
		return nil, fmt.Errorf("enrichment produced an invalid CRTDL: %w", err)
	}
	return content, nil
}

// ErrEnrichment marks an error of the CRTDL preprocessing configuration, in
// contrast to an error of the CRTDL file.
var ErrEnrichment = errors.New("CRTDL preprocessing failed")

// EffectiveCRTDL returns the CRTDL that the pipeline steps use: the parsed file,
// enriched when CRTDL preprocessing is enabled and has enrichments. It writes
// no file. An error that comes from the enrichments wraps ErrEnrichment.
func EffectiveCRTDL(config models.ProjectConfig, crtdlPath string) (*models.CRTDLDocument, error) {
	doc, enriched, err := enrichCRTDLFile(config.Services.CRTDLPreprocessing, crtdlPath)
	if err != nil || !enriched {
		return doc, err
	}
	if _, err := serializeVerifiedCRTDL(doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEnrichment, err)
	}
	return doc, nil
}

// enrichCRTDLFile parses the CRTDL and applies the configured enrichments.
// enriched is false when preprocessing is disabled or has no enrichments; doc
// is then the parsed original.
func enrichCRTDLFile(preprocessing models.CRTDLPreprocessingConfig, crtdlPath string) (doc *models.CRTDLDocument, enriched bool, err error) {
	originalDoc, err := services.ParseCRTDL(crtdlPath)
	if err != nil {
		return nil, false, fmt.Errorf("failed to parse CRTDL: %w", err)
	}
	if !preprocessing.Enabled {
		return originalDoc, false, nil
	}

	enrichments, err := services.LoadEnrichments(preprocessing)
	if err != nil {
		return nil, false, fmt.Errorf("%w: failed to load enrichments: %w", ErrEnrichment, err)
	}
	if len(enrichments) == 0 {
		return originalDoc, false, nil
	}

	enrichedDoc, err := services.EnrichCRTDL(*originalDoc, enrichments)
	if err != nil {
		return nil, false, fmt.Errorf("%w: failed to enrich CRTDL: %w", ErrEnrichment, err)
	}
	return &enrichedDoc, true, nil
}

// copyOriginalCRTDL copies job.CRTDLPath verbatim into jobDir/crtdl.json.
func copyOriginalCRTDL(job *models.PipelineJob, jobDir string, logger *lib.Logger) error {
	content, err := os.ReadFile(job.CRTDLPath)
	if err != nil {
		return fmt.Errorf("failed to read CRTDL file: %w", err)
	}
	return saveCRTDL(job, jobDir, "crtdl.json", content, logger)
}

// isPreparedCRTDLPath reports whether path is the canonical prepared CRTDL
// inside jobDir (crtdl.json or enriched-crtdl.json). A path that merely lives
// inside jobDir under some other name still needs preparation.
func isPreparedCRTDLPath(path, jobDir string) bool {
	if filepath.Clean(filepath.Dir(path)) != filepath.Clean(jobDir) {
		return false
	}
	switch filepath.Base(path) {
	case "crtdl.json", "enriched-crtdl.json":
		return true
	}
	return false
}

// saveCRTDL writes content to jobDir/filename and repoints job.CRTDLPath.
func saveCRTDL(job *models.PipelineJob, jobDir, filename string, content []byte, logger *lib.Logger) error {
	crtdlPath := filepath.Join(jobDir, filename)
	if err := os.WriteFile(crtdlPath, content, 0644); err != nil {
		return fmt.Errorf("failed to save CRTDL to job directory: %w", err)
	}
	job.CRTDLPath = crtdlPath
	logger.Info("CRTDL saved to job directory", "path", crtdlPath)
	return nil
}
