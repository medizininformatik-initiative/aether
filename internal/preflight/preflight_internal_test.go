package preflight

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckCRTDLAgainstLookup_FailsWithoutLookup(t *testing.T) {
	var err error
	assert.NotPanics(t, func() { err = checkCRTDLAgainstLookup(&state{}) })

	require.Error(t, err)
	assert.Contains(t, err.Error(), "lookup file")
}
