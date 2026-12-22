package services

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/google/uuid"
	"github.com/spf13/viper"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// expandEnvVarsHookFunc returns a mapstructure decode hook that expands ${VAR}
// references in every string value before it is decoded into the config struct.
func expandEnvVarsHookFunc() mapstructure.DecodeHookFuncType {
	return func(from reflect.Type, _ reflect.Type, data any) (any, error) {
		if from.Kind() != reflect.String {
			return data, nil
		}
		return ExpandEnvVars(data.(string)), nil
	}
}

// stringToDurationHookFunc returns a mapstructure decode hook that parses string
// values destined for time.Duration fields, accepting both ISO 8601 ("PT30M")
// and Go ("30m") formats. Non-string sources are left for the default decoder.
func stringToDurationHookFunc() mapstructure.DecodeHookFuncType {
	durationType := reflect.TypeOf(time.Duration(0))
	return func(from reflect.Type, to reflect.Type, data any) (any, error) {
		if from.Kind() != reflect.String || to != durationType {
			return data, nil
		}
		return lib.ParseDuration(data.(string))
	}
}

// ExpandEnvVars expands environment variable references of any case, in either
// the ${VAR} or bare $VAR form, using os.Expand tokenizing. A reference whose
// variable is set (including to an empty string) is replaced by its value. A
// reference whose variable is unset is left intact as a literal $name, so config
// values that legitimately contain "$" sequences (e.g. secrets like "pa$$w0rd")
// are preserved rather than silently emptied. Note an unset ${name} collapses to
// the bare form $name. A '$' not followed by a name (a trailing '$' or a '$'
// before whitespace) is always a literal dollar sign.
func ExpandEnvVars(s string) string {
	return os.Expand(s, func(name string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return "$" + name
	})
}

// bindEnvOverrides registers an AETHER_* environment binding for every leaf
// field of the config struct, walking nested structs via their mapstructure
// tags. Binding is required because viper's AutomaticEnv only consults keys it
// already knows; an unbound nested key absent from the YAML file is never looked
// up. Binding an unset variable is safe: viper returns no value, so the field
// keeps the default from models.DefaultConfig().
func bindEnvOverrides(t reflect.Type, prefix string) {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("mapstructure"), ",")
		if name == "" || name == "-" {
			continue
		}
		key := name
		if prefix != "" {
			key = prefix + "." + name
		}
		fieldType := field.Type
		for fieldType.Kind() == reflect.Pointer {
			fieldType = fieldType.Elem()
		}
		// Recurse into nested config structs; everything else (time.Duration,
		// slices, maps, scalars) is a bindable leaf.
		if fieldType.Kind() == reflect.Struct {
			bindEnvOverrides(fieldType, key)
			continue
		}
		_ = viper.BindEnv(key)
	}
}

// refuseRemovedKeys stops a config file that still uses a key that aether no
// longer reads. Silence would let the pipeline run with different behavior than
// the file asks for, so each removed key gets an error that names its
// replacement. It examines the parsed file, because a key with an empty value
// is absent from viper.AllKeys().
func refuseRemovedKeys() error {
	dimp, ok := viper.Get("services.dimp").(map[string]any)
	if !ok {
		return nil
	}
	if _, found := dimp["experimental_v3"]; found {
		return fmt.Errorf("services.dimp.experimental_v3 is removed: the FHIR-Pseudonymizer accepts the anonymization configuration on the stable $de-identify operation since v2.34.0. Move the path to services.dimp.anonymization_config")
	}
	return nil
}

// LoadConfig loads configuration from the given file and merges with CLI flags.
// The config file path is required; auto-discovery of ./aether.yaml or
// ~/.config/aether/aether.yaml is intentionally not performed.
// Priority order (highest to lowest):
//  1. CLI flags (via viper bindings)
//  2. Environment variables
//  3. Configuration file
//  4. Default values
func LoadConfig(configFile string) (*models.ProjectConfig, error) {
	config, err := readConfigFile(configFile)
	if err != nil {
		return nil, err
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	if config.Services.CRTDLPreprocessing.Enabled {
		if _, err := LoadEnrichments(config.Services.CRTDLPreprocessing); err != nil {
			return nil, fmt.Errorf("invalid configuration: %w", err)
		}
	}
	if err := EnsureJobsDir(config.JobsDir); err != nil {
		return nil, err
	}
	warnIgnoredS3AuthKeys(config)
	return config, nil
}

// LoadSendConfig loads the configuration for `aether send`. It does not
// validate the pipeline, because the command runs no pipeline. The caller
// validates the send settings.
func LoadSendConfig(configFile string) (*models.ProjectConfig, error) {
	config, err := readConfigFile(configFile)
	if err != nil {
		return nil, err
	}
	if err := config.ValidateCommon(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	if err := EnsureJobsDir(config.JobsDir); err != nil {
		return nil, err
	}
	warnIgnoredS3AuthKeys(config)
	return config, nil
}

// warnIgnoredS3AuthKeys warns about auth keys that s3_upload does not use.
func warnIgnoredS3AuthKeys(config *models.ProjectConfig) {
	keys := config.Services.Send.IgnoredS3AuthKeys()
	if len(keys) == 0 {
		return
	}
	lib.DefaultLogger.Warn("send_as s3_upload uses only username and password for the proxy; aether ignores these auth keys",
		"keys", strings.Join(keys, ", "))
}

// readConfigFile decodes the file, the environment overrides and the defaults
// into a configuration. It does not validate the result.
func readConfigFile(configFile string) (*models.ProjectConfig, error) {
	if configFile == "" {
		return nil, fmt.Errorf("config file is required: pass aether.yaml as the first positional argument (e.g. `aether pipeline start aether.yaml crtdl.json`)")
	}
	// Start from a clean singleton so repeated loads don't accumulate stale
	// config or env bindings from a previous call.
	viper.Reset()
	viper.SetConfigFile(configFile)

	// Enable AETHER_ environment overrides. The key replacer maps nested config
	// keys to env names, e.g. services.torch.base_url -> AETHER_SERVICES_TORCH_BASE_URL.
	viper.SetEnvPrefix("AETHER")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	// AutomaticEnv only consults keys viper already knows (keys present in the
	// file plus bound keys), so a nested key absent from the file would never be
	// looked up. Binding every config key makes all of them overridable via env,
	// including keys omitted from the YAML file. BindEnv relies on the prefix set
	// just above to form the AETHER_* variable name.
	bindEnvOverrides(reflect.TypeOf(models.ProjectConfig{}), "")

	if err := viper.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config file %q: %w", configFile, err)
	}

	if err := refuseRemovedKeys(); err != nil {
		return nil, err
	}

	// Start from the declared defaults and overlay only the keys present in the
	// config file. mapstructure leaves struct fields whose keys are absent from
	// the source untouched, so an omitted field keeps its DefaultConfig value.
	config := models.DefaultConfig()

	decodeHook := mapstructure.ComposeDecodeHookFunc(
		expandEnvVarsHookFunc(),
		stringToDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
	)
	if err := viper.Unmarshal(&config, viper.DecodeHook(decodeHook)); err != nil {
		return nil, fmt.Errorf("failed to decode configuration: %w", err)
	}
	return &config, nil
}

// GetConfigFilePath returns the path to the config file that was loaded
func GetConfigFilePath() string {
	return viper.ConfigFileUsed()
}

// SetConfigValue allows runtime override of config values
// Useful for CLI flag overrides
func SetConfigValue(key string, value any) {
	viper.Set(key, value)
}

// BindFlagToConfig binds a CLI flag to a configuration key
// This allows CLI flags to override config file values
func BindFlagToConfig(flagName string, configKey string) error {
	return viper.BindPFlag(configKey, nil) // Will be bound by cobra command
}

// EnsureJobsDir creates the jobs directory when it is missing. For an existing
// directory it checks that the directory is writable.
func EnsureJobsDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(path, 0755); err != nil {
				return fmt.Errorf("failed to create jobs directory: %w", err)
			}
			return nil
		}
		return fmt.Errorf("cannot access jobs directory: %w", err)
	}

	if !info.IsDir() {
		return fmt.Errorf("jobs_dir is not a directory: %s", path)
	}

	testFile := fmt.Sprintf("%s/.write_test_%s", path, uuid.New().String())
	f, err := os.Create(testFile)
	if err != nil {
		return fmt.Errorf("jobs directory is not writable: %w", err)
	}
	_ = f.Close()
	_ = os.Remove(testFile)

	return nil
}
