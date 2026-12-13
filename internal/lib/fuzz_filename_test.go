package lib_test

import (
	"testing"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

// FuzzCompressedFilename checks the pair of functions that add and remove the
// ".zst" suffix.
//
// Invariants:
//   - A name with the compression suffix removed is no longer a compressed name.
//   - Adding the suffix is idempotent.
func FuzzCompressedFilename(f *testing.F) {
	seeds := []string{
		"", "Patient.ndjson", "Patient.ndjson.zst", "Patient.NDJSON.ZST",
		"x.ZST", "x.zst", ".zst", "a.zst.zst", "dir/Patient.ndjson",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, name string) {
		// IsCompressedFile decides whether the suffix is present. If it says yes,
		// GetUncompressedFilename must remove something.
		if lib.IsCompressedFile(name) && lib.GetUncompressedFilename(name) == name {
			t.Fatalf("IsCompressedFile(%q) is true, but GetUncompressedFilename strips nothing", name)
		}

		compressed := lib.GetCompressedFilename(name, true)
		if again := lib.GetCompressedFilename(compressed, true); again != compressed {
			t.Fatalf("GetCompressedFilename is not idempotent for %q: %q -> %q", name, compressed, again)
		}
	})
}
