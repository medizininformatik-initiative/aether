package testhelpers

import (
	"net/http"
	"testing"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/pipeline"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

// newFlatteningStepFixture installs fake as the flattener of the flattening
// step and writes one provenance-linked Patient into the import directory of a
// job. It returns the job and its directory.
// InstallFakeFlattener makes the flattening step use fake until the test ends.
func InstallFakeFlattener(t *testing.T, fake services.Flattener) {
	t.Helper()
	pipeline.SetFlattenerFactoryForTesting(
		func(models.FlatteningConfig, models.RetryConfig, *http.Transport, *lib.Logger) services.Flattener {
			return fake
		},
	)
	t.Cleanup(pipeline.ResetFlattenerFactory)
}
