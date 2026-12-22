package ui_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
	"github.com/medizininformatik-initiative/aether/internal/ui"
)

func TestSpinner_StopWithMessage_PrintsOnlyTheFinalLine(t *testing.T) {
	tests := map[string]struct {
		success bool
		marker  string
	}{
		"success": {success: true, marker: "✓ Done message (completed in "},
		"failure": {success: false, marker: "✗ Done message (failed after "},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			spinner := ui.NewSpinner("Initial message")
			spinner.Start()
			read := testhelpers.CaptureStdoutForTest(t)

			spinner.StopWithMessage(tc.success, "Done message")
			output := read()

			assert.False(t, spinner.IsActive())
			assert.Contains(t, output, tc.marker)
			assert.NotContains(t, output, "elapsed")
			assert.NotContains(t, output, "\r")
			assert.NotContains(t, output, "Initial message")
		})
	}
}
