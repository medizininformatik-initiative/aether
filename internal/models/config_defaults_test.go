package models_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestZeroValueResolvesToTheDeclaredDefault(t *testing.T) {
	defaults := models.DefaultConfig().Services

	t.Run("TORCH request timeout", func(t *testing.T) {
		assert.Equal(t, defaults.TORCH.RequestTimeout, (&models.TORCHConfig{}).EffectiveRequestTimeout())
	})
	t.Run("TORCH download stall timeout", func(t *testing.T) {
		assert.Equal(t, defaults.TORCH.DownloadStallTimeout, (&models.TORCHConfig{}).EffectiveDownloadStallTimeout())
	})
	t.Run("validation timeout", func(t *testing.T) {
		assert.Equal(t, defaults.Validation.Timeout, (&models.ValidationConfig{}).RequestTimeout())
	})
	t.Run("DIMP timeout", func(t *testing.T) {
		assert.Equal(t, defaults.DIMP.Timeout, (&models.DIMPConfig{}).RequestTimeout())
	})
	t.Run("send batch size", func(t *testing.T) {
		assert.Equal(t, defaults.Send.BatchSize, (&models.SendConfig{}).GetBatchSize())
	})
	t.Run("flattening batch limit", func(t *testing.T) {
		assert.Equal(t, defaults.Flattening.BatchSizeMB*1024*1024, (&models.FlatteningConfig{}).GetBatchSizeBytes())
	})
}

func TestExplicitValueOverridesTheDefault(t *testing.T) {
	assert.Equal(t, 7, (&models.SendConfig{BatchSize: 7}).GetBatchSize())
	assert.Equal(t, 3*1024*1024, (&models.FlatteningConfig{BatchSizeMB: 3}).GetBatchSizeBytes())
}

func TestDefaultConfigHasNoPlaceholderSteps(t *testing.T) {
	assert.Empty(t, models.DefaultConfig().Pipeline.EnabledSteps)
}

func TestFlatteningBatchLimitMustNotBeNegative(t *testing.T) {
	config := models.DefaultFlatteningConfig()
	config.ServiceURL = "http://localhost:8080"
	config.LookupPath = "lookup.json"
	config.BatchSizeMB = -1

	assert.ErrorContains(t, config.Validate(), "batch_size_mb")
}
