package pipeline

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func TestBuildGroupViews_FailsWhenGroupProfileIsNotInLookup(t *testing.T) {
	groups := []models.AttributeGroup{{
		ID:             "g1",
		Name:           "UnknownGroup",
		GroupReference: "https://example.com/StructureDefinition/Unknown",
	}}
	builder := services.NewViewDefinitionBuilder(nil)
	writer := services.NewViewDefinitionWriter(t.TempDir())

	_, err := buildGroupViews(groups, builder, writer, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "UnknownGroup")
}

func makeBundleEntry(resource map[string]any) map[string]any {
	return map[string]any{"resource": resource}
}

func makeProv(targetRefs []string, groupID string) map[string]any {
	targets := make([]any, len(targetRefs))
	for i, ref := range targetRefs {
		targets[i] = map[string]any{"reference": ref}
	}
	return map[string]any{
		"resourceType": "Provenance",
		"target":       targets,
		"entity": []any{
			map[string]any{
				"role": "source",
				"what": map[string]any{
					"identifier": map[string]any{
						"system": models.AttributeGroupNamingSystem,
						"value":  groupID,
					},
				},
			},
		},
	}
}

func splitBundleMap(t *testing.T, bundle map[string]any) ([]bundleEntry, models.ProvenanceIndex) {
	t.Helper()
	raw, err := json.Marshal(bundle)
	require.NoError(t, err)
	return splitBundle(raw)
}

func TestSplitBundle(t *testing.T) {
	t.Run("indexes the targets of the Provenance entries", func(t *testing.T) {
		patient := map[string]any{"resourceType": "Patient", "id": "p1"}
		prov := makeProv([]string{"Patient/p1", "Condition/c1"}, "group-x")
		bundle := map[string]any{
			"resourceType": "Bundle",
			"entry":        []any{makeBundleEntry(patient), makeBundleEntry(prov)},
		}

		entries, index := splitBundleMap(t, bundle)
		assert.Equal(t, []string{"group-x"}, index["Patient/p1"])
		assert.Equal(t, []string{"group-x"}, index["Condition/c1"])
		assert.Len(t, index, 2)
		require.Len(t, entries, 1)
		assert.Equal(t, "Patient/p1", entries[0].ref)
		assert.JSONEq(t, `{"resourceType":"Patient","id":"p1"}`, string(entries[0].raw))
	})

	t.Run("returns nothing for non-array entry", func(t *testing.T) {
		entries, index := splitBundleMap(t, map[string]any{"resourceType": "Bundle", "entry": "not an array"})
		assert.Empty(t, entries)
		assert.Empty(t, index)
	})

	t.Run("returns nothing for missing entry", func(t *testing.T) {
		entries, index := splitBundleMap(t, map[string]any{"resourceType": "Bundle"})
		assert.Empty(t, entries)
		assert.Empty(t, index)
	})

	t.Run("skips malformed entries", func(t *testing.T) {
		bundle := map[string]any{
			"resourceType": "Bundle",
			"entry": []any{
				"not a map",
				map[string]any{"fullUrl": "urn:uuid:no-resource"},
				map[string]any{"resource": "not a map"},
				map[string]any{"resource": map[string]any{"id": "no-type"}},
				makeBundleEntry(makeProv([]string{"Patient/p1"}, "group-x")),
			},
		}
		entries, index := splitBundleMap(t, bundle)
		assert.Empty(t, entries)
		assert.Equal(t, models.ProvenanceIndex{"Patient/p1": {"group-x"}}, index)
	})

	t.Run("returns empty index for bundle without Provenance", func(t *testing.T) {
		patient := map[string]any{"resourceType": "Patient", "id": "p1"}
		entries, index := splitBundleMap(t, map[string]any{"resourceType": "Bundle", "entry": []any{makeBundleEntry(patient)}})
		assert.Len(t, entries, 1)
		assert.Empty(t, index)
	})
}

func TestExtractAttributeGroupID(t *testing.T) {
	entityWithSystem := func(system, value string) []any {
		return []any{
			map[string]any{
				"role": "source",
				"what": map[string]any{
					"identifier": map[string]any{
						"system": system,
						"value":  value,
					},
				},
			},
		}
	}

	tests := []struct {
		name       string
		provenance map[string]any
		want       string
	}{
		{
			name:       "missing entity array",
			provenance: map[string]any{"resourceType": "Provenance"},
			want:       "",
		},
		{
			name:       "entity is not an array",
			provenance: map[string]any{"entity": "not-an-array"},
			want:       "",
		},
		{
			name:       "empty entity array",
			provenance: map[string]any{"entity": []any{}},
			want:       "",
		},
		{
			name:       "entity entry of wrong type",
			provenance: map[string]any{"entity": []any{"not-a-map", 42}},
			want:       "",
		},
		{
			name:       "entity missing what",
			provenance: map[string]any{"entity": []any{map[string]any{"role": "source"}}},
			want:       "",
		},
		{
			name:       "what is not a map",
			provenance: map[string]any{"entity": []any{map[string]any{"what": "not-a-map"}}},
			want:       "",
		},
		{
			name: "what missing identifier",
			provenance: map[string]any{"entity": []any{
				map[string]any{"what": map[string]any{"reference": "Patient/1"}},
			}},
			want: "",
		},
		{
			name: "identifier is not a map",
			provenance: map[string]any{"entity": []any{
				map[string]any{"what": map[string]any{"identifier": "not-a-map"}},
			}},
			want: "",
		},
		{
			name:       "identifier system does not match naming system",
			provenance: map[string]any{"entity": entityWithSystem("https://example.com/other", "group-x")},
			want:       "",
		},
		{
			name:       "matching system with missing value",
			provenance: map[string]any{"entity": []any{map[string]any{"what": map[string]any{"identifier": map[string]any{"system": models.AttributeGroupNamingSystem}}}}},
			want:       "",
		},
		{
			name:       "matching system with empty value",
			provenance: map[string]any{"entity": entityWithSystem(models.AttributeGroupNamingSystem, "")},
			want:       "",
		},
		{
			name:       "matching system yields group ID",
			provenance: map[string]any{"entity": entityWithSystem(models.AttributeGroupNamingSystem, "group-a")},
			want:       "group-a",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				assert.Equal(t, tt.want, extractAttributeGroupID(tt.provenance))
			})
		})
	}
}

func TestPerGroupBudget(t *testing.T) {
	tests := []struct {
		name           string
		batchSizeBytes int
		numGroups      int
		want           int
	}{
		{name: "even division", batchSizeBytes: 100, numGroups: 4, want: 25},
		{name: "budget below one byte clamps to one", batchSizeBytes: 10, numGroups: 100, want: 1},
		{name: "single group gets full budget", batchSizeBytes: 100, numGroups: 1, want: 100},
		{name: "integer division truncates but stays at least one", batchSizeBytes: 3, numGroups: 2, want: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, perGroupBudget(tt.batchSizeBytes, tt.numGroups))
		})
	}
}

func TestBuildProvenanceIndex(t *testing.T) {
	t.Run("maps each target reference to attribute group ID", func(t *testing.T) {
		provs := []map[string]any{
			makeProv([]string{"Patient/1", "Condition/2"}, "group-a"),
			makeProv([]string{"Observation/3"}, "group-b"),
		}
		index := buildProvenanceIndex(provs)
		assert.Equal(t, []string{"group-a"}, index["Patient/1"])
		assert.Equal(t, []string{"group-a"}, index["Condition/2"])
		assert.Equal(t, []string{"group-b"}, index["Observation/3"])
	})

	t.Run("appends multiple group IDs for the same reference", func(t *testing.T) {
		provs := []map[string]any{
			makeProv([]string{"Procedure/1"}, "group-a"),
			makeProv([]string{"Procedure/1"}, "group-b"),
		}
		index := buildProvenanceIndex(provs)
		assert.ElementsMatch(t, []string{"group-a", "group-b"}, index["Procedure/1"])
	})

	t.Run("skips Provenance without attribute group entity", func(t *testing.T) {
		prov := map[string]any{
			"target": []any{map[string]any{"reference": "Patient/1"}},
			"entity": []any{
				map[string]any{
					"role": "source",
					"what": map[string]any{
						"identifier": map[string]any{
							"system": "https://example.com/other-system",
							"value":  "x",
						},
					},
				},
			},
		}
		assert.Empty(t, buildProvenanceIndex([]map[string]any{prov}))
	})

	t.Run("skips Provenance with non-array target", func(t *testing.T) {
		prov := map[string]any{
			"target": "not-an-array",
			"entity": []any{
				map[string]any{
					"what": map[string]any{
						"identifier": map[string]any{
							"system": models.AttributeGroupNamingSystem,
							"value":  "group-x",
						},
					},
				},
			},
		}
		assert.Empty(t, buildProvenanceIndex([]map[string]any{prov}))
	})

	t.Run("skips non-map target entries and missing references", func(t *testing.T) {
		prov := map[string]any{
			"target": []any{
				"not-a-map",
				map[string]any{"display": "no reference"},
				map[string]any{"reference": ""},
				map[string]any{"reference": "Patient/1"},
			},
			"entity": []any{
				map[string]any{
					"what": map[string]any{
						"identifier": map[string]any{
							"system": models.AttributeGroupNamingSystem,
							"value":  "group-x",
						},
					},
				},
			},
		}
		index := buildProvenanceIndex([]map[string]any{prov})
		assert.Len(t, index, 1)
		assert.Equal(t, []string{"group-x"}, index["Patient/1"])
	})

	t.Run("skips Provenance with non-array entity", func(t *testing.T) {
		prov := map[string]any{
			"target": []any{map[string]any{"reference": "Patient/1"}},
			"entity": "not-an-array",
		}
		assert.Empty(t, buildProvenanceIndex([]map[string]any{prov}))
	})

	t.Run("skips entity with non-map what", func(t *testing.T) {
		prov := map[string]any{
			"target": []any{map[string]any{"reference": "Patient/1"}},
			"entity": []any{
				map[string]any{"what": "not-a-map"},
			},
		}
		assert.Empty(t, buildProvenanceIndex([]map[string]any{prov}))
	})

	t.Run("returns empty index for empty input", func(t *testing.T) {
		assert.Empty(t, buildProvenanceIndex(nil))
		assert.Empty(t, buildProvenanceIndex([]map[string]any{}))
	})
}

func TestNewCheckedFlattener_FailsWhenCACertFileIsMissing(t *testing.T) {
	job := &models.PipelineJob{Config: models.DefaultConfig()}
	job.Config.TLS.CACertPath = "/nonexistent/ca.pem"

	_, err := newCheckedFlattener(job, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "/nonexistent/ca.pem")
}
