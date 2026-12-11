package models_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestDiffConfigKeys_EqualConfigsHaveNoDifference(t *testing.T) {
	assert.Empty(t, models.DiffConfigKeys(models.DefaultConfig(), models.DefaultConfig()))
}

func TestDiffConfigKeys_NamesChangedNestedScalars(t *testing.T) {
	a := models.DefaultConfig()
	b := models.DefaultConfig()
	b.Services.Send.Transfer.ProjectIdentifier = "other"

	assert.Equal(t, []string{"services.send.transfer.project_identifier"}, models.DiffConfigKeys(a, b))

	b.Services.DIMP.URL = "http://dimp.example"
	b.Retry.MaxAttempts = 9
	b.JobsDir = "./elsewhere"

	assert.Equal(t, []string{
		"services.dimp.url",
		"services.send.transfer.project_identifier",
		"retry.max_attempts",
		"jobs_dir",
	}, models.DiffConfigKeys(a, b))
}

func TestDiffConfigKeys_ComparesDurationsPointersAndSlicesAsOneKey(t *testing.T) {
	failOnError := false
	a := models.DefaultConfig()
	b := models.DefaultConfig()
	b.Services.DIMP.Timeout = time.Hour
	b.Services.Validation.FailOnError = &failOnError
	b.Services.Flattening.Formats = []string{"csv", "parquet", "json"}
	b.Pipeline.EnabledSteps = []models.StepName{models.StepLocalImport, models.StepDIMP}

	assert.Equal(t, []string{
		"services.dimp.timeout",
		"services.flattening.formats",
		"services.validation.fail_on_error",
		"pipeline.enabled_steps",
	}, models.DiffConfigKeys(a, b))
}

func TestDiffConfigKeys_TreatsNilAndEmptyCollectionsAsEqual(t *testing.T) {
	a := models.DefaultConfig()
	b := models.DefaultConfig()
	a.Services.Flattening.Formats = nil
	b.Services.Flattening.Formats = []string{}
	a.Pipeline.EnabledSteps = []models.StepName{}
	b.Pipeline.EnabledSteps = nil
	a.Services.CRTDLPreprocessing.Enrichments = []models.GroupEnrichment{{
		GroupReference:  "g",
		AttributesToAdd: []models.EnrichmentAttribute{{AttributeRef: "x", LinkedGroups: []string{}}},
	}}
	b.Services.CRTDLPreprocessing.Enrichments = []models.GroupEnrichment{{
		GroupReference:  "g",
		AttributesToAdd: []models.EnrichmentAttribute{{AttributeRef: "x"}},
	}}

	assert.Empty(t, models.DiffConfigKeys(a, b))

	b.Services.CRTDLPreprocessing.Enrichments[0].AttributesToAdd[0].LinkedGroups = []string{"p"}

	assert.Equal(t, []string{"services.crtdl_preprocessing.enrichments"}, models.DiffConfigKeys(a, b))
}

func TestDiffConfigKeys_ComparesTheTargetsOfNonNilPointers(t *testing.T) {
	yes, alsoYes, no := true, true, false
	a := models.DefaultConfig()
	b := models.DefaultConfig()
	a.Services.Validation.FailOnError = &yes
	b.Services.Validation.FailOnError = &alsoYes

	assert.Empty(t, models.DiffConfigKeys(a, b))

	b.Services.Validation.FailOnError = &no

	assert.Equal(t, []string{"services.validation.fail_on_error"}, models.DiffConfigKeys(a, b))
}

func TestDiffConfigKeys_ReturnsNoValues(t *testing.T) {
	a := models.DefaultConfig()
	b := models.DefaultConfig()
	a.Services.Send.Auth.Password = "old-secret-value"
	b.Services.Send.Auth.Password = "new-secret-value"

	keys := models.DiffConfigKeys(a, b)

	assert.Equal(t, []string{"services.send.auth.password"}, keys)
	joined := strings.Join(keys, ",")
	assert.NotContains(t, joined, "old-secret-value")
	assert.NotContains(t, joined, "new-secret-value")
}

// DiffConfigKeys names a value by its mapstructure tag and ignores a field
// that has none, so each field of the configuration must have one.
func TestDiffConfigKeys_EachConfigFieldHasAKey(t *testing.T) {
	var untagged []string
	var walk func(typ reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("mapstructure"), ",")
			if name == "" || name == "-" {
				untagged = append(untagged, path+field.Name)
				continue
			}
			if field.Type.Kind() == reflect.Struct {
				walk(field.Type, path+field.Name+".")
			}
		}
	}

	walk(reflect.TypeOf(models.ProjectConfig{}), "")

	assert.Empty(t, untagged)
}
