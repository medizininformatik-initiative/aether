package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/lib"
)

const testViewDefinition = `{"select": [{"column": [{"name": "family", "path": "name.family", "type": "string"}]}]}`

// TestCommandLogLevel_FollowsVerboseFlag covers the level of the command
// logger: --verbose enables DEBUG, so the lookup finding locations show.
func TestCommandLogLevel_FollowsVerboseFlag(t *testing.T) {
	t.Cleanup(func() { verbose = false })

	verbose = false
	assert.Equal(t, lib.LogLevelInfo, commandLogLevel())

	verbose = true
	assert.Equal(t, lib.LogLevelDebug, commandLogLevel())
}
