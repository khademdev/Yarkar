package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig writes a config file at <dir>/.yarkar/config.toml and returns
// dir. An empty body means no file is written.
func writeConfig(t *testing.T, dir, body string) string {
	t.Helper()
	if body == "" {
		return dir
	}
	path := filepath.Join(dir, ".yarkar", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return dir
}

func TestLoadDefaults(t *testing.T) {
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"gpt-4o-mini\"\n")
	project := t.TempDir()

	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: project, Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BaseURL != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, DefaultBaseURL)
	}
	if cfg.Lang != DefaultLang {
		t.Errorf("Lang = %q, want %q", cfg.Lang, DefaultLang)
	}
	if cfg.Port != 0 {
		t.Errorf("Port = %d, want 0", cfg.Port)
	}
	if cfg.Model != "gpt-4o-mini" {
		t.Errorf("Model = %q, want gpt-4o-mini", cfg.Model)
	}
}

func TestPrecedence(t *testing.T) {
	home := writeConfig(t, t.TempDir(), `schema_version = 1
base_url = "https://home.example/v1"
model = "home-model"
lang = "en"
port = 1111
`)
	project := writeConfig(t, t.TempDir(), `schema_version = 1
base_url = "https://project.example/v1/"
model = "project-model"
port = 2222
`)
	env := []string{
		EnvBaseURL + "=https://env.example/v1",
		EnvAPIKey + "=sk-secret-value",
		EnvModel + "=env-model",
		EnvLang + "=fa",
		EnvPort + "=3333",
	}

	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: project, Env: env})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BaseURL != "https://env.example/v1" {
		t.Errorf("BaseURL = %q", cfg.BaseURL)
	}
	if cfg.Model != "env-model" {
		t.Errorf("Model = %q", cfg.Model)
	}
	if cfg.Lang != "fa" {
		t.Errorf("Lang = %q", cfg.Lang)
	}
	if cfg.Port != 3333 {
		t.Errorf("Port = %d", cfg.Port)
	}
	if cfg.APIKey != "sk-secret-value" {
		t.Errorf("APIKey was not read from env")
	}
}

func TestProjectOverridesHomeAndHomeOverridesDefaults(t *testing.T) {
	home := writeConfig(t, t.TempDir(), `schema_version = 1
base_url = "https://home.example/v1/"
model = "home-model"
lang = "en"
`)
	project := writeConfig(t, t.TempDir(), `schema_version = 1
base_url = "https://project.example/v1/"
`)

	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: project, Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BaseURL != "https://project.example/v1" {
		t.Errorf("BaseURL = %q, want project value without trailing slash", cfg.BaseURL)
	}
	if cfg.Model != "home-model" {
		t.Errorf("Model = %q, want home-model", cfg.Model)
	}
	if cfg.Lang != "en" {
		t.Errorf("Lang = %q, want en", cfg.Lang)
	}
}

func TestMissingFilesAreIgnored(t *testing.T) {
	cfg, err := Load(LoadOptions{
		HomeDir:    t.TempDir(),
		ProjectDir: t.TempDir(),
		Env:        []string{EnvModel + "=m"},
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != "m" {
		t.Errorf("Model = %q, want m", cfg.Model)
	}
}

func TestSchemaVersionErrors(t *testing.T) {
	cases := map[string]string{
		"missing":     "model = \"m\"\n",
		"unsupported": "schema_version = 2\nmodel = \"m\"\n",
		"negative":    "schema_version = -1\nmodel = \"m\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			home := writeConfig(t, t.TempDir(), body)
			_, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), "schema_version") {
				t.Errorf("error = %q, want mention of schema_version", err)
			}
		})
	}
}

func TestBadTOML(t *testing.T) {
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = [unterminated\n")
	_, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "parse config file") {
		t.Errorf("error = %q, want parse error", err)
	}
}

func TestAPIKeyInConfigFileIsRejected(t *testing.T) {
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"m\"\napi_key = \"sk-in-file\"\n")
	_, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "api_key") {
		t.Errorf("error = %q, want mention of api_key", err)
	}
	if strings.Contains(err.Error(), "sk-in-file") {
		t.Errorf("error leaked the secret value: %q", err)
	}
}

func TestUnknownKeysIgnored(t *testing.T) {
	home := writeConfig(t, t.TempDir(), `schema_version = 1
model = "m"
future_option = "value"
[future_section]
x = 1
`)
	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != "m" {
		t.Errorf("Model = %q, want m", cfg.Model)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]struct {
		env  []string
		want string
	}{
		"missing model":     {env: []string{}, want: "model is not set"},
		"blank model":       {env: []string{EnvModel + "=   "}, want: "model is not set"},
		"bad base_url":      {env: []string{EnvModel + "=m", EnvBaseURL + "=ftp://example.com"}, want: "invalid base_url"},
		"base_url no host":  {env: []string{EnvModel + "=m", EnvBaseURL + "=http://"}, want: "invalid base_url"},
		"unsupported lang":  {env: []string{EnvModel + "=m", EnvLang + "=de"}, want: "unsupported lang"},
		"bad port":          {env: []string{EnvModel + "=m", EnvPort + "=abc"}, want: "invalid YARKAR_PORT"},
		"port out of range": {env: []string{EnvModel + "=m", EnvPort + "=70000"}, want: "out of range"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(LoadOptions{HomeDir: t.TempDir(), ProjectDir: t.TempDir(), Env: tc.env})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestConfigPathReplacesDefaultFiles(t *testing.T) {
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"home-model\"\n")
	dir := t.TempDir()
	custom := filepath.Join(dir, "custom.toml")
	if err := os.WriteFile(custom, []byte("schema_version = 1\nmodel = \"custom-model\"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), ConfigPath: custom, Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != "custom-model" {
		t.Errorf("Model = %q, want custom-model", cfg.Model)
	}

	if _, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), ConfigPath: filepath.Join(dir, "missing.toml"), Env: []string{}}); err == nil {
		t.Fatal("expected error for missing ConfigPath")
	}
}

func TestCommandTimeoutConfig(t *testing.T) {
	// Default when unset.
	cfg, err := Load(LoadOptions{HomeDir: t.TempDir(), ProjectDir: t.TempDir(), Env: []string{EnvModel + "=m"}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CommandTimeoutSeconds != 60 {
		t.Errorf("default = %d, want 60", cfg.CommandTimeoutSeconds)
	}
	if DefaultCommandTimeoutSeconds != 60 {
		t.Errorf("DefaultCommandTimeoutSeconds = %d, want 60", DefaultCommandTimeoutSeconds)
	}

	// File value loads.
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"m\"\ncommand_timeout_seconds = 120\n")
	cfg, err = Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CommandTimeoutSeconds != 120 {
		t.Errorf("value = %d, want 120", cfg.CommandTimeoutSeconds)
	}

	// Out-of-range values in the file fail.
	for _, v := range []int{0, -5, 601} {
		home := writeConfig(t, t.TempDir(), fmt.Sprintf("schema_version = 1\nmodel = \"m\"\ncommand_timeout_seconds = %d\n", v))
		if _, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}}); err == nil {
			t.Errorf("command_timeout_seconds = %d was accepted", v)
		}
	}

	// Direct Config validation fills the default and rejects out-of-range.
	c := Config{SchemaVersion: SchemaVersion, BaseURL: DefaultBaseURL, Model: "m", Lang: "fa"}
	if err := c.Validate(); err != nil || c.CommandTimeoutSeconds != DefaultCommandTimeoutSeconds {
		t.Errorf("Validate = %v, timeout = %d", err, c.CommandTimeoutSeconds)
	}
	for _, v := range []int{-1, 601} {
		c := Config{SchemaVersion: SchemaVersion, BaseURL: DefaultBaseURL, Model: "m", Lang: "fa", CommandTimeoutSeconds: v}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "command_timeout_seconds") {
			t.Errorf("Validate(%d) = %v, want command_timeout_seconds error", v, err)
		}
	}
}

func TestContextWindowConfig(t *testing.T) {
	// Default when unset.
	cfg, err := Load(LoadOptions{HomeDir: t.TempDir(), ProjectDir: t.TempDir(), Env: []string{EnvModel + "=m"}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ContextWindowTokens != DefaultContextWindowTokens {
		t.Errorf("default = %d, want %d", cfg.ContextWindowTokens, DefaultContextWindowTokens)
	}

	// File value loads.
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"m\"\ncontext_window_tokens = 32000\n")
	cfg, err = Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ContextWindowTokens != 32000 {
		t.Errorf("value = %d, want 32000", cfg.ContextWindowTokens)
	}

	// Out-of-range values in the file fail.
	for _, v := range []int{0, -5, 999, 10000001} {
		home := writeConfig(t, t.TempDir(), fmt.Sprintf("schema_version = 1\nmodel = \"m\"\ncontext_window_tokens = %d\n", v))
		if _, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{}}); err == nil {
			t.Errorf("context_window_tokens = %d was accepted", v)
		}
	}

	// Direct Config validation fills the default and rejects out-of-range.
	c := Config{SchemaVersion: SchemaVersion, BaseURL: DefaultBaseURL, Model: "m", Lang: "fa"}
	if err := c.Validate(); err != nil || c.ContextWindowTokens != DefaultContextWindowTokens {
		t.Errorf("Validate = %v, window = %d", err, c.ContextWindowTokens)
	}
	for _, v := range []int{-1, 500, 10000001} {
		c := Config{SchemaVersion: SchemaVersion, BaseURL: DefaultBaseURL, Model: "m", Lang: "fa", ContextWindowTokens: v}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "context_window_tokens") {
			t.Errorf("Validate(%d) = %v, want context_window_tokens error", v, err)
		}
	}
}

func TestStringRedactsAPIKey(t *testing.T) {
	cfg := Config{SchemaVersion: 1, BaseURL: DefaultBaseURL, Model: "m", Lang: "fa", APIKey: "sk-top-secret"}
	for _, out := range []string{cfg.String(), cfg.GoString(), fmt.Sprintf("%v", cfg), fmt.Sprintf("%#v", cfg)} {
		if strings.Contains(out, "sk-top-secret") {
			t.Errorf("output leaked API key: %q", out)
		}
	}
	if !strings.Contains(cfg.String(), "<redacted>") {
		t.Errorf("String() = %q, want redacted marker", cfg.String())
	}
}

func TestEmptyAPIKeyInString(t *testing.T) {
	cfg := Config{}
	if !strings.Contains(cfg.String(), "<unset>") {
		t.Errorf("String() = %q, want <unset>", cfg.String())
	}
}

func TestEmptyEnvValuesAreIgnored(t *testing.T) {
	home := writeConfig(t, t.TempDir(), "schema_version = 1\nmodel = \"file-model\"\nbase_url = \"https://file.example/v1\"\nlang = \"en\"\n")
	env := []string{
		EnvModel + "=",
		EnvBaseURL + "=",
		EnvLang + "=",
		EnvPort + "=",
		EnvAPIKey + "=",
	}
	cfg, err := Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: env})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != "file-model" || cfg.BaseURL != "https://file.example/v1" || cfg.Lang != "en" {
		t.Errorf("empty env values overrode file config: %+v", cfg)
	}
	if cfg.APIKey != "" {
		t.Errorf("APIKey = %q, want empty", cfg.APIKey)
	}

	// Whitespace-only port is also ignored.
	cfg, err = Load(LoadOptions{HomeDir: home, ProjectDir: t.TempDir(), Env: []string{EnvPort + "=   "}})
	if err != nil {
		t.Fatalf("Load whitespace port: %v", err)
	}
	if cfg.Port != 0 {
		t.Errorf("Port = %d, want 0", cfg.Port)
	}
}
