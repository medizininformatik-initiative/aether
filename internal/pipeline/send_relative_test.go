package pipeline

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelativeName(t *testing.T) {
	name, err := relativeName("/in", "/in/sub/a.csv")
	require.NoError(t, err)
	assert.Equal(t, "sub/a.csv", name)
}

func TestRelativeName_ReturnsErrorWithoutRelativePath(t *testing.T) {
	_, err := relativeName("/in", "relative/a.csv")
	require.Error(t, err)
}
