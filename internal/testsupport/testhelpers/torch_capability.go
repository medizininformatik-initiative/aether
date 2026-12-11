package testhelpers

import (
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func CapabilityClient(config models.TORCHConfig, logger *lib.Logger) *services.TORCHClient {
	httpClient := services.NewHTTPClient(30*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)
	return services.NewTORCHClient(config, httpClient, logger)
}

func QuietLogger() *lib.Logger { return lib.NewLogger(lib.LogLevelError) }
