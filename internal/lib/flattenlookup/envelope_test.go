package flattenlookup_test

import (
	"testing"

	flattenlookup "github.com/medizininformatik-initiative/aether/internal/lib/flattenlookup"
)

func TestUnwrapReturnsArrayFormUnchanged(t *testing.T) {
	data := []byte(`[{"url": "u"}]`)

	profiles, version, err := flattenlookup.Unwrap(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(profiles) != string(data) {
		t.Fatalf("expected the input unchanged, got: %s", profiles)
	}
	if version != "" {
		t.Fatalf("expected no version for the array form, got: %q", version)
	}
}

func TestUnwrapReturnsProfilesAndVersionOfObjectForm(t *testing.T) {
	profiles, version, err := flattenlookup.Unwrap([]byte(`{"version": "v1.2.3", "profiles": [{"url": "u"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(profiles) != `[{"url": "u"}]` {
		t.Fatalf("unexpected profiles: %s", profiles)
	}
	if version != "v1.2.3" {
		t.Fatalf("unexpected version: %q", version)
	}
}

func TestUnwrapRejectsMalformedObject(t *testing.T) {
	if _, _, err := flattenlookup.Unwrap([]byte(`{"version": "v1", "profiles": [`)); err == nil {
		t.Fatal("expected an error for a malformed object")
	}
}

func TestUnwrapRejectsOtherTopLevelValues(t *testing.T) {
	for _, in := range []string{`"text"`, `42`, `null`, `true`, ``} {
		if _, _, err := flattenlookup.Unwrap([]byte(in)); err == nil {
			t.Errorf("expected an error for %q", in)
		}
	}
}
