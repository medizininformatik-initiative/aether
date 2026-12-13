package models_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

// FuzzDetectDuplicateFHIRFiles checks that the duplicate detection sees a
// compressed and an uncompressed copy of the same resource file as a pair.
//
// Invariant: if two accepted FHIR file names differ only by the compression
// suffix or by the case of the extensions, DetectDuplicateFHIRFiles reports an
// error.
func FuzzDetectDuplicateFHIRFiles(f *testing.F) {
	f.Add("Patient.ndjson\nPatient.ndjson.zst")
	f.Add("Patient.ndjson\nPatient.NDJSON.ZST")
	f.Add("Patient.ndjson\nCondition.ndjson")
	f.Add("Patient.ndjson\npatient.ndjson.zst")
	f.Add("")

	f.Fuzz(func(t *testing.T, joined string) {
		var files []string
		for _, name := range strings.Split(joined, "\n") {
			if name != "" && models.IsValidFHIRFile(name) {
				files = append(files, name)
			}
		}
		if len(files) < 2 {
			return
		}

		err := models.DetectDuplicateFHIRFiles(files)

		if err != nil {
			return
		}

		// Two names are one file when they differ only by the .zst suffix or by
		// the case of the extensions. The case of the stem is significant.
		seen := make(map[string]string)
		wantDuplicate := false
		for _, name := range files {
			base := filepath.Base(name)
			key := base
			if n := len(key) - len(".zst"); n >= 0 && strings.EqualFold(key[n:], ".zst") {
				key = key[:n]
			}
			key = key[:len(key)-len(".ndjson")]
			if prev, ok := seen[key]; ok && prev != base {
				wantDuplicate = true
			}
			seen[key] = base
		}
		if !wantDuplicate {
			return
		}
		t.Fatalf("DetectDuplicateFHIRFiles(%q) returned no error, but two names in the list are one file", files)
	})
}

// FuzzIsSafePath checks the guard against path traversal.
//
// Invariant: a path that IsSafePath accepts stays inside the base directory
// after filepath.Join.
func FuzzIsSafePath(f *testing.F) {
	seeds := []string{
		"", "a.ndjson", "sub/a.ndjson", "../etc/passwd", "/etc/passwd",
		"./a", "a/../../b", "..foo", "...", "a/..", `..\windows`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, path string) {
		if !models.IsSafePath(path) {
			return
		}

		const base = "/base"
		joined := filepath.Clean(filepath.Join(base, path))
		if joined != base && !strings.HasPrefix(joined, base+string(filepath.Separator)) {
			t.Fatalf("IsSafePath(%q) accepted the path, but it resolves to %q outside %q", path, joined, base)
		}
	})
}
