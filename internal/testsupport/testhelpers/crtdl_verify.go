package testhelpers

import (
	"path/filepath"
	"runtime"
)

// ValidCRTDLFixture is a CRTDL document that the schema and the
// cross-reference checks accept without findings. The path is absolute, so
// it does not depend on the working directory of the test.
var ValidCRTDLFixture = fixturePath("../../lib/crtdl/testdata/diagnosis_linked_with_encounter_corrected.json")

func fixturePath(relative string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), relative)
}
