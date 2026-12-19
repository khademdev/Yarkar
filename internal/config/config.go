// Package config loads Yarkar configuration from TOML files and environment
// variables.
//
// Precedence, lowest to highest:
//  1. ~/.yarkar/config.toml
//  2. <project>/.yarkar/config.toml
//  3. environment variables (YARKAR_BASE_URL, YARKAR_API_KEY, YARKAR_MODEL,
//     YARKAR_LANG, YARKAR_PORT)
//
// API keys are accepted only from the environment. A config file that defines
// api_key is rejected so that secrets never sit in a file we might log.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// SchemaVersion is the config schema version this build understands.
	SchemaVersion = 1
	// DefaultBaseURL is used when no base_url is configured.
	DefaultBaseURL = "https://api.openai.com/v1"
	// DefaultLang is the default UI and reply language.
	DefaultLang = "fa"
	// DefaultCommandTimeoutSeconds is the default run_command timeout.
	DefaultCommandTimeoutSeconds = 60
	// MaxCommandTimeoutSeconds is the largest allowed run_command timeout.
	MaxCommandTimeoutSeconds = 600
	// DefaultContextWindowTokens is the default model context window in tokens.
	DefaultContextWindowTokens = 128000
	// MinContextWindowTokens and MaxContextWindowTokens bound context_window_tokens.
	MinContextWindowTokens = 1000
	MaxContextWindowTokens = 10000000
)

// Environment variable names. They override config files.
const (
	EnvBaseURL = "YARKAR_BASE_URL"
	EnvAPIKey  = "YARKAR_API_KEY"
	EnvModel   = "YARKAR_MODEL"
	EnvLang    = "YARKAR_LANG"
	EnvPort    = "YARKAR_PORT"
)

// Config is the resolved Yarkar configuration.
type Config struct {
	SchemaVersion         int    `toml:"schema_version"`
	BaseURL               string `toml:"base_url"`
	Model                 string `toml:"model"`
	Lang                  string `toml:"lang"`
	Port                  int    `toml:"port"`
	CommandTimeoutSeconds int    `toml:"command_timeout_seconds"`
	ContextWindowTokens   int    `toml:"context_window_tokens"`
	APIKey                string `toml:"-"`
}

// LoadOptions controls where configuration comes from. Empty fields fall back
// to the real environment.
type LoadOptions struct {
	// HomeDir is the user's home directory. Defaults to os.UserHomeDir.
	HomeDir string
	// ProjectDir is the project root. Defaults to the current directory.
	ProjectDir string
	// ConfigPath, when set, replaces the home and project config files.
	// It must exist.
	ConfigPath string
	// Env is a list of "KEY=VALUE" entries. Defaults to os.Environ.
	Env []string
}

// fileConfig mirrors the TOML file schema. API keys are intentionally absent.
type fileConfig struct {
	SchemaVersion         int    `toml:"schema_version"`
	BaseURL               string `toml:"base_url"`
	Model                 string `toml:"model"`
	Lang                  string `toml:"lang"`
	Port                  int    `toml:"port"`
	CommandTimeoutSeconds int    `toml:"command_timeout_seconds"`
	ContextWindowTokens   int    `toml:"context_window_tokens"`
}

// Load reads config files, applies environment overrides, validates the
// result, and returns the resolved configuration.
func Load(opts LoadOptions) (Config, error) {
	cfg := Config{
		SchemaVersion:         SchemaVersion,
		BaseURL:               DefaultBaseURL,
		Lang:                  DefaultLang,
		CommandTimeoutSeconds: DefaultCommandTimeoutSeconds,
		ContextWindowTokens:   DefaultContextWindowTokens,
	}

	if opts.ConfigPath != "" {
		if err := loadFile(opts.ConfigPath, &cfg, true); err != nil {
			return Config{}, err
		}
	} else {
		home := opts.HomeDir
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return Config{}, fmt.Errorf("resolve home directory: %w", err)
			}
		}
		if err := loadFile(filepath.Join(home, ".yarkar", "config.toml"), &cfg, false); err != nil {
			return Config{}, err
		}

		project := opts.ProjectDir
		if project == "" {
			var err error
			project, err = os.Getwd()
			if err != nil {
				return Config{}, fmt.Errorf("resolve project directory: %w", err)
			}
		}
		if err := loadFile(filepath.Join(project, ".yarkar", "config.toml"), &cfg, false); err != nil {
			return Config{}, err
		}
	}

	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	if err := applyEnv(&cfg, env); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// loadFile decodes one TOML file into cfg. A missing optional file is not an
// error. Errors never include file contents.
func loadFile(path string, cfg *Config, required bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if required {
			return fmt.Errorf("config file %s does not exist", path)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read config file %s: %w", path, err)
	}

	var fc fileConfig
	md, err := toml.Decode(string(data), &fc)
	if err != nil {
		// The toml package error points at a line but does not echo values.
		return fmt.Errorf("parse config file %s: %w", path, err)
	}
	if md.IsDefined("api_key") {
		return fmt.Errorf("config file %s: api_key is not allowed in config files; set %s instead", path, EnvAPIKey)
	}
	if fc.SchemaVersion == 0 {
		return fmt.Errorf("config file %s: missing schema_version; add schema_version = %d", path, SchemaVersion)
	}
	if fc.SchemaVersion != SchemaVersion {
		return fmt.Errorf("config file %s: unsupported schema_version %d (supported: %d)", path, fc.SchemaVersion, SchemaVersion)
	}

	// Unknown keys are ignored on purpose so newer files still load.
	if fc.BaseURL != "" {
		cfg.BaseURL = fc.BaseURL
	}
	if fc.Model != "" {
		cfg.Model = fc.Model
	}
	if fc.Lang != "" {
		cfg.Lang = fc.Lang
	}
	if fc.Port != 0 {
		cfg.Port = fc.Port
	}
	if md.IsDefined("command_timeout_seconds") {
		if fc.CommandTimeoutSeconds < 1 || fc.CommandTimeoutSeconds > MaxCommandTimeoutSeconds {
			return fmt.Errorf("config file %s: command_timeout_seconds must be between 1 and %d", path, MaxCommandTimeoutSeconds)
		}
		cfg.CommandTimeoutSeconds = fc.CommandTimeoutSeconds
	}
	if md.IsDefined("context_window_tokens") {
		if fc.ContextWindowTokens < MinContextWindowTokens || fc.ContextWindowTokens > MaxContextWindowTokens {
			return fmt.Errorf("config file %s: context_window_tokens must be between %d and %d", path, MinContextWindowTokens, MaxContextWindowTokens)
		}
		cfg.ContextWindowTokens = fc.ContextWindowTokens
	}
	return nil
}

// applyEnv overrides cfg with non-empty variables present in env. Empty
// values are ignored so an exported-but-empty variable does not erase a value
// from a config file.
func applyEnv(cfg *Config, env []string) error {
	vars := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		vars[key] = value
	}
	if v := vars[EnvBaseURL]; v != "" {
		cfg.BaseURL = v
	}
	if v := vars[EnvAPIKey]; v != "" {
		cfg.APIKey = v
	}
	if v := vars[EnvModel]; v != "" {
		cfg.Model = v
	}
	if v := vars[EnvLang]; v != "" {
		cfg.Lang = v
	}
	if v := vars[EnvPort]; strings.TrimSpace(v) != "" {
		port, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s: must be an integer between 0 and 65535", EnvPort)
		}
		cfg.Port = port
	}
	return nil
}

// Validate checks field values and fills defaults for empty optional fields.
func (c *Config) Validate() error {
	if c.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %d (supported: %d)", c.SchemaVersion, SchemaVersion)
	}
	if c.BaseURL == "" {
		c.BaseURL = DefaultBaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid base_url %q: must be an http or https URL", c.BaseURL)
	}
	if strings.TrimSpace(c.Model) == "" {
		return errors.New("model is not set: set model in config.toml or " + EnvModel)
	}
	if c.Lang == "" {
		c.Lang = DefaultLang
	}
	if c.Lang != "fa" && c.Lang != "en" {
		return fmt.Errorf("unsupported lang %q (supported: fa, en)", c.Lang)
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("port %d is out of range (0-65535)", c.Port)
	}
	if c.CommandTimeoutSeconds == 0 {
		c.CommandTimeoutSeconds = DefaultCommandTimeoutSeconds
	}
	if c.CommandTimeoutSeconds < 1 || c.CommandTimeoutSeconds > MaxCommandTimeoutSeconds {
		return fmt.Errorf("command_timeout_seconds %d is out of range (1-%d)", c.CommandTimeoutSeconds, MaxCommandTimeoutSeconds)
	}
	if c.ContextWindowTokens == 0 {
		c.ContextWindowTokens = DefaultContextWindowTokens
	}
	if c.ContextWindowTokens < MinContextWindowTokens || c.ContextWindowTokens > MaxContextWindowTokens {
		return fmt.Errorf("context_window_tokens %d is out of range (%d-%d)", c.ContextWindowTokens, MinContextWindowTokens, MaxContextWindowTokens)
	}
	return nil
}

// String returns a description of the config with the API key redacted.
func (c Config) String() string {
	key := "<unset>"
	if c.APIKey != "" {
		key = "<redacted>"
	}
	return fmt.Sprintf("Config{SchemaVersion:%d BaseURL:%q Model:%q Lang:%q Port:%d CommandTimeoutSeconds:%d ContextWindowTokens:%d APIKey:%s}",
		c.SchemaVersion, c.BaseURL, c.Model, c.Lang, c.Port, c.CommandTimeoutSeconds, c.ContextWindowTokens, key)
}

// GoString keeps %#v from printing the API key.
func (c Config) GoString() string {
	return c.String()
}
