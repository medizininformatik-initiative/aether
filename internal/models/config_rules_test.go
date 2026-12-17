package models_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func rulesConfig() models.ProjectConfig {
	cfg := models.DefaultConfig()
	cfg.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport}
	return cfg
}

func TestProjectConfig_Validate_SplitThreshold(t *testing.T) {
	tests := []struct {
		mb     int
		errMsg string
	}{
		{0, "bundle_split_threshold_mb must be > 0"},
		{-1, "bundle_split_threshold_mb must be > 0"},
		{1, ""},
		{100, ""},
		{101, "bundle_split_threshold_mb must be <= 100"},
	}
	for _, tc := range tests {
		cfg := rulesConfig()
		cfg.Services.DIMP.BundleSplitThresholdMB = tc.mb
		err := cfg.Validate()
		if tc.errMsg == "" {
			require.NoError(t, err, "threshold %d", tc.mb)
		} else {
			require.ErrorContains(t, err, tc.errMsg, "threshold %d", tc.mb)
		}
	}
}

func TestProjectConfig_Validate_CompressionLevel(t *testing.T) {
	for _, level := range []string{"fastest", "default", "better", "best", "BEST", ""} {
		cfg := rulesConfig()
		cfg.Compression.Level = level
		assert.NoError(t, cfg.Validate(), "level %q", level)
	}
	cfg := rulesConfig()
	cfg.Compression.Level = "ultra"
	require.ErrorContains(t, cfg.Validate(), `invalid compression level "ultra"`)
}

func TestProjectConfig_Validate_ConsecutiveWaitSteps(t *testing.T) {
	cfg := rulesConfig()
	cfg.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport, models.StepWait, models.StepWait}
	require.ErrorContains(t, cfg.Validate(), "consecutive wait steps not allowed at position 2")

	cfg.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport, models.StepWait, models.StepFlattening, models.StepWait}
	assert.NoError(t, cfg.Validate())
}

func TestProjectConfig_Validate_WaitStepFirst(t *testing.T) {
	cfg := rulesConfig()
	cfg.Pipeline.EnabledSteps = []models.StepName{models.StepWait, models.StepLocalImport}
	require.Error(t, cfg.Validate())
}
