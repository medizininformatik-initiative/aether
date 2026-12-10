package unit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

// TestExpandEnvVars tests environment variable expansion
func TestExpandEnvVars(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		envVars     map[string]string
		unset       []string
		expected    string
		errContains string
	}{
		{name: "Simple variable expansion", input: "${MYVAR}", envVars: map[string]string{"MYVAR": "value"}, expected: "value"},
		{name: "Variable with surrounding text", input: "prefix_${MYVAR}_suffix", envVars: map[string]string{"MYVAR": "test"}, expected: "prefix_test_suffix"},
		{name: "Multiple variables", input: "${VAR1}_${VAR2}", envVars: map[string]string{"VAR1": "first", "VAR2": "second"}, expected: "first_second"},
		{name: "No variables", input: "just_plain_text", envVars: map[string]string{}, expected: "just_plain_text"},
		{name: "Lowercase braced variable", input: "${myvar}", envVars: map[string]string{"myvar": "value"}, expected: "value"},
		{name: "Mixed-case braced variable", input: "${Mixed_Case}", envVars: map[string]string{"Mixed_Case": "value"}, expected: "value"},
		{name: "Unset braced variable is an error", input: "${MISSING}", unset: []string{"MISSING"}, errContains: "MISSING"},
		{name: "Unset lowercase braced variable is an error", input: "${missing}", unset: []string{"missing"}, errContains: "missing"},
		{name: "Bare variable stays literal", input: "$MYVAR", envVars: map[string]string{"MYVAR": "value"}, expected: "$MYVAR"},
		{name: "Bare variable with adjacent text stays literal", input: "prefix_$MYVAR-suffix", envVars: map[string]string{"MYVAR": "test"}, expected: "prefix_$MYVAR-suffix"},
		{name: "Bare unset variable stays literal", input: "$MISSING", unset: []string{"MISSING"}, expected: "$MISSING"},
		{name: "Trailing literal dollar preserved", input: "pass$", expected: "pass$"},
		{name: "Dollar before space preserved", input: "cost 5$ total", expected: "cost 5$ total"},
		{name: "Secret with $name preserved", input: "s3cr$et", envVars: map[string]string{"et": "X"}, expected: "s3cr$et"},
		{name: "Secret with double dollar preserved", input: "pa$$w0rd", expected: "pa$$w0rd"},
		{name: "Bare variable in secret-like value stays literal", input: "tok_$SECRET_END", envVars: map[string]string{"SECRET_END": "abc"}, expected: "tok_$SECRET_END"},
		{name: "Empty reference is an error", input: "${}", errContains: "invalid environment variable reference"},
		{name: "Unterminated reference is an error", input: "${VAR", envVars: map[string]string{"VAR": "v"}, errContains: "unterminated"},
		{name: "Default syntax is an invalid reference", input: "${VAR:-x}", errContains: "invalid environment variable reference"},
		{name: "Name starting with a digit is an invalid reference", input: "${1VAR}", errContains: "invalid environment variable reference"},
		{name: "Double dollar before brace", input: "$${VAR}", envVars: map[string]string{"VAR": "v"}, expected: "$v"},
		{name: "Variable set to empty string", input: "prefix_${VAR}_suffix", envVars: map[string]string{"VAR": ""}, expected: "prefix__suffix"},
		{name: "Value is inserted literally", input: "${VAR}", envVars: map[string]string{"VAR": "a${OTHER}b"}, unset: []string{"OTHER"}, expected: "a${OTHER}b"},
		{name: "Second reference unset is an error", input: "${FIRST}_${SECOND}", envVars: map[string]string{"FIRST": "a"}, unset: []string{"SECOND"}, errContains: "SECOND"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.envVars {
				t.Setenv(k, v)
			}
			for _, k := range tt.unset {
				t.Setenv(k, "x")
				require.NoError(t, os.Unsetenv(k))
			}

			result, err := services.ExpandEnvVars(tt.input)
			if tt.errContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func writeExpansionConfig(t *testing.T, extraServices string) string {
	t.Helper()
	tmpDir := t.TempDir()
	jobsDir := filepath.Join(tmpDir, "jobs")
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(jobsDir, 0755))
	require.NoError(t, os.MkdirAll(dataDir, 0755))

	content := `
pipeline:
  enabled_steps:
    - local_import
jobs_dir: "` + jobsDir + `"
services:
  local_import:
    dir: "` + dataDir + `"
` + extraServices
	configFile := filepath.Join(tmpDir, "config.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0644))
	viper.Reset()
	return configFile
}

func TestLoadConfig_UnsetEnvVarReferenceNamesVariableAndKey(t *testing.T) {
	t.Setenv("AETHER_TEST_UNSET_1237", "x")
	require.NoError(t, os.Unsetenv("AETHER_TEST_UNSET_1237"))

	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "${AETHER_TEST_UNSET_1237}"
`)

	_, err := services.LoadConfig(configFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AETHER_TEST_UNSET_1237")
	assert.Contains(t, err.Error(), "services.torch.auth.password")
}

func TestLoadConfig_BareDollarStaysLiteral(t *testing.T) {
	t.Setenv("SECRET_END", "abc")
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "tok_$SECRET_END"
`)

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	assert.Equal(t, "tok_$SECRET_END", config.Services.TORCH.Auth.Password)
}

func TestLoadConfig_BracedEnvVarExpands(t *testing.T) {
	t.Setenv("AETHER_TEST_SET_1237", "abc")
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "tok_${AETHER_TEST_SET_1237}"
`)

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	assert.Equal(t, "tok_abc", config.Services.TORCH.Auth.Password)
}

func TestLoadConfig_OverrideValueExpands(t *testing.T) {
	t.Setenv("AETHER_TEST_SET_1237", "abc")
	t.Setenv("AETHER_SERVICES_TORCH_AUTH_PASSWORD", "tok_${AETHER_TEST_SET_1237}_$X")
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "file"
`)

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	assert.Equal(t, "tok_abc_$X", config.Services.TORCH.Auth.Password)
}

func TestLoadConfig_UnterminatedReferenceHidesValue(t *testing.T) {
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "pa${ssw0rd"
`)

	_, err := services.LoadConfig(configFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unterminated")
	assert.Contains(t, err.Error(), "services.torch.auth.password")
	assert.NotContains(t, err.Error(), "ssw0rd")
}

func TestLoadConfig_InvalidReferenceHidesValue(t *testing.T) {
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "pa${s3cr et}word"
`)

	_, err := services.LoadConfig(configFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid environment variable reference")
	assert.Contains(t, err.Error(), "services.torch.auth.password")
	assert.NotContains(t, err.Error(), "s3cr")
}

func TestLoadConfig_DefaultSyntaxHidesDefault(t *testing.T) {
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "${TORCH_PASSWORD:-hunter2}"
`)

	_, err := services.LoadConfig(configFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid environment variable reference")
	assert.Contains(t, err.Error(), "services.torch.auth.password")
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestLoadConfig_ExampleConfigLoadsWithoutVariables(t *testing.T) {
	for _, name := range []string{"S3_BUCKET", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		t.Setenv(name, "x")
		require.NoError(t, os.Unsetenv(name))
	}
	t.Setenv("AETHER_JOBS_DIR", t.TempDir())

	_, err := services.LoadConfig(filepath.Join("..", "..", "config", "aether.example.yaml"))
	require.NoError(t, err)
}

func TestLoadConfig_EnvVarValueIsNotExpandedAgain(t *testing.T) {
	t.Setenv("AETHER_TEST_VAR_A_1237", "x${AETHER_TEST_VAR_B_1237}y")
	t.Setenv("AETHER_TEST_VAR_B_1237", "x")
	require.NoError(t, os.Unsetenv("AETHER_TEST_VAR_B_1237"))
	configFile := writeExpansionConfig(t, `  torch:
    base_url: "http://localhost:8080"
    auth:
      username: "user"
      password: "${AETHER_TEST_VAR_A_1237}"
`)

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	assert.Equal(t, "x${AETHER_TEST_VAR_B_1237}y", config.Services.TORCH.Auth.Password)
}

// TestLoadConfig_EmptyPath verifies LoadConfig errors when no config path is supplied.
// Auto-discovery of ./aether.yaml and ~/.config/aether/aether.yaml was removed: the
// caller must always pass an explicit config path (now a positional argument).
func TestLoadConfig_EmptyPath(t *testing.T) {
	viper.Reset()

	_, err := services.LoadConfig("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config file is required")
}

// TestLoadConfig_CreateJobsDir tests that jobs directory is created if it doesn't exist
func TestLoadConfig_CreateJobsDir(t *testing.T) {
	tmpDir := t.TempDir()
	jobsDir := filepath.Join(tmpDir, "new_jobs")

	// Ensure dir doesn't exist
	assert.NoDirExists(t, jobsDir)

	// Create a minimal config file pointing to this directory
	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + jobsDir + `
pipeline:
  enabled_steps:
    - local_import
    - dimp
services:
  dimp:
    url: "http://localhost:8080"
    bundle_split_threshold_mb: 10
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	viper.Reset()

	// Load config
	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	require.NotNil(t, config)

	// Verify directory was created
	assert.DirExists(t, jobsDir)
	assert.Equal(t, jobsDir, config.JobsDir)
}

// TestLoadConfig_InvalidJobsDir tests error handling for invalid jobs directory
func TestLoadConfig_InvalidJobsDir(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a file where we want a directory
	jobsDir := filepath.Join(tmpDir, "jobs")
	f, err := os.Create(jobsDir)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	// Create a config file
	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + jobsDir + `
pipeline:
  enabled_steps:
    - local_import
services:
  dimp:
    url: "http://localhost:8080"
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	viper.Reset()

	_, loadErr := services.LoadConfig(configFile)
	require.Error(t, loadErr)
	assert.Contains(t, loadErr.Error(), "jobs_dir is not a directory")
}

// TestLoadConfig_EnvVarOverride tests environment variable override of config values
func TestLoadConfig_EnvVarOverride(t *testing.T) {
	tmpDir := t.TempDir()
	jobsDir := filepath.Join(tmpDir, "jobs")

	// Create config file
	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + jobsDir + `
pipeline:
  enabled_steps:
    - local_import
services:
  dimp:
    url: "http://localhost:8080"
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))
	require.NoError(t, os.MkdirAll(jobsDir, 0755))

	viper.Reset()

	// Set environment variable to override jobs_dir
	overrideJobsDir := filepath.Join(tmpDir, "override_jobs")
	require.NoError(t, os.MkdirAll(overrideJobsDir, 0755))
	require.NoError(t, os.Setenv("AETHER_JOBS_DIR", overrideJobsDir))
	defer func() { _ = os.Unsetenv("AETHER_JOBS_DIR") }()

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)

	// Verify environment variable was used
	assert.Equal(t, overrideJobsDir, config.JobsDir)
}

// TestGetConfigFilePath tests getting the loaded config file path
func TestGetConfigFilePath(t *testing.T) {
	viper.Reset()

	// Initially no config file
	path := services.GetConfigFilePath()
	assert.Equal(t, "", path)

	// After loading a config
	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(""), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "jobs"), 0755))

	viper.Reset()
	_, _ = services.LoadConfig(configFile)

	path = services.GetConfigFilePath()
	assert.Equal(t, configFile, path)
}

// TestSetConfigValue tests setting config values at runtime
func TestSetConfigValue(t *testing.T) {
	viper.Reset()

	// Set a value
	services.SetConfigValue("test.key", "test_value")

	// Verify it was set
	assert.Equal(t, "test_value", viper.GetString("test.key"))
}

// TestLoadConfig_ParsedPipeline tests that pipeline steps are correctly parsed
func TestLoadConfig_ParsedPipeline(t *testing.T) {
	tmpDir := t.TempDir()
	jobsDir := filepath.Join(tmpDir, "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0755))

	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + jobsDir + `
pipeline:
  enabled_steps:
    - local_import
    - dimp
    - validation
services:
  dimp:
    url: "http://localhost:8080"
    bundle_split_threshold_mb: 10
  validation:
    url: "http://localhost:8081/fhir"
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	viper.Reset()

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)

	// Verify pipeline steps were parsed
	assert.NotEmpty(t, config.Pipeline.EnabledSteps)
}

// TestLoadConfig_MultipleServices tests loading multiple service configurations
func TestLoadConfig_MultipleServices(t *testing.T) {
	tmpDir := t.TempDir()
	jobsDir := filepath.Join(tmpDir, "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0755))

	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + jobsDir + `
pipeline:
  enabled_steps:
    - local_import
    - dimp
services:
  dimp:
    url: "http://dimp:8080"
    bundle_split_threshold_mb: 20
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	viper.Reset()

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)

	// Verify all services loaded
	assert.Equal(t, "http://dimp:8080", config.Services.DIMP.URL)
	assert.Equal(t, 20, config.Services.DIMP.BundleSplitThresholdMB)
}

// TestLoadConfig_ExplicitDIMPURL tests that explicit DIMP URL is preserved from config
func TestLoadConfig_ExplicitDIMPURL(t *testing.T) {
	tmpDir := t.TempDir()

	// Create config with explicit DIMP URL
	configFile := filepath.Join(tmpDir, "config.yaml")
	configContent := `jobs_dir: ` + filepath.Join(tmpDir, "custom_jobs") + `
pipeline:
  enabled_steps:
    - local_import
    - dimp
services:
  dimp:
    url: "http://my-dimp:9999"
    bundle_split_threshold_mb: 50
`
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	viper.Reset()

	config, err := services.LoadConfig(configFile)
	require.NoError(t, err)
	require.NotNil(t, config)

	// Verify explicit DIMP URL is preserved
	assert.Equal(t, "http://my-dimp:9999", config.Services.DIMP.URL)
	assert.Equal(t, 50, config.Services.DIMP.BundleSplitThresholdMB)
}
