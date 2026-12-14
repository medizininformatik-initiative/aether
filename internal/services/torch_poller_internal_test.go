package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExtractProgressDiagnostics(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"information diagnostic": {
			body: `{"resourceType":"OperationOutcome","issue":[{"severity":"information","diagnostics":"Batch 2 of 5"}]}`,
			want: "Batch 2 of 5",
		},
		"skips issues that are not information": {
			body: `{"resourceType":"OperationOutcome","issue":[{"severity":"warning","diagnostics":"slow"},{"severity":"information","diagnostics":"Batch 3 of 5"}]}`,
			want: "Batch 3 of 5",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, extractProgressDiagnostics([]byte(tc.body)))
		})
	}
}

func TestSafeErrorAnswer(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"empty body": {
			body: ``,
			want: "",
		},
		"outcome keeps severity and code, drops diagnostics": {
			body: `{"resourceType":"OperationOutcome","issue":[{"severity":"error","code":"processing","diagnostics":"Patient/123 not found"}]}`,
			want: "OperationOutcome: error/processing; " + hiddenBodyText,
		},
		"outcome with several issues": {
			body: `{"resourceType":"OperationOutcome","issue":[{"severity":"error","code":"processing","diagnostics":"x"},{"severity":"warning","code":"incomplete","diagnostics":"y"}]}`,
			want: "OperationOutcome: error/processing, warning/incomplete; " + hiddenBodyText,
		},
		"free text is hidden": {
			body: `Patient/123 is missing`,
			want: hiddenBodyText,
		},
		"JSON that is not an outcome is hidden": {
			body: `{"message":"Patient/123"}`,
			want: hiddenBodyText,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, safeErrorAnswer([]byte(tc.body)))
		})
	}
}
