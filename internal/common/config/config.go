package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Config holds all Inngest CLI settings and credentials.
type Config struct {
	// APIKey is an Inngest API key (recommended for CLI/CI use); takes precedence over SigningKey
	APIKey string `json:"api_key,omitempty"`
	// SigningKey is used for REST API auth (Bearer token)
	SigningKey string `json:"signing_key,omitempty"`
	// SigningKeyFallback is used when the primary signing key fails (e.g. during key rotation)
	SigningKeyFallback string `json:"signing_key_fallback,omitempty"`
	// EventKey is used for sending events via inn.gs/e/{key}
	EventKey string `json:"event_key,omitempty"`
	// ActiveEnv is the currently selected environment (e.g. "production", "staging")
	ActiveEnv string `json:"active_env,omitempty"`
	// APIBaseURL overrides the default API URL (for self-hosted Inngest)
	APIBaseURL string `json:"api_base_url,omitempty"`
	// DevServerURL is the dev server URL (default http://localhost:8288)
	DevServerURL string `json:"dev_server_url,omitempty"`
	// EventAPIBaseURL overrides the Event API host (default https://inn.gs)
	EventAPIBaseURL string `json:"event_api_base_url,omitempty"`
}

// Defaults for the URL settings.
const (
	DefaultAPIBaseURL   = "https://api.inngest.com"
	DefaultDevServerURL = "http://localhost:8288"
)

var (
	configPath    string
	configPathErr error
	once          sync.Once

	// Injected for testing. Default to stdlib functions.
	userConfigDirFn     = os.UserConfigDir
	jsonMarshalIndentFn = json.MarshalIndent
)

// ResetForTest resets the cached config path so tests can set INNGEST_CLI_CONFIG.
// Only call from tests.
func ResetForTest() {
	once = sync.Once{}
	configPath = ""
	configPathErr = nil
}

// DefaultConfigPath returns the config file path using cross-platform resolution:
//  1. XDG_CONFIG_HOME env var → $XDG_CONFIG_HOME/inngest/cli.json (freedesktop basedir spec)
//  2. os.UserConfigDir() → {result}/inngest/cli.json (~/Library/Application Support on macOS, %AppData% on Windows, ~/.config on Linux)
//  3. Fallback: ~/.config/inngest/cli.json (only if os.UserConfigDir fails)
//
// Note: the INNGEST_CLI_CONFIG override is handled by Path().
func DefaultConfigPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "inngest", "cli.json")
	}
	if dir, err := userConfigDirFn(); err == nil {
		return filepath.Join(dir, "inngest", "cli.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "inngest", "cli.json")
}

// errInvalidConfigEnv explains what INNGEST_CLI_CONFIG must look like.
var errInvalidConfigEnv = errors.New("INNGEST_CLI_CONFIG must be an absolute path to a .json file with no \"..\" segments")

func getConfigPath() (string, error) {
	once.Do(func() {
		configPath, configPathErr = resolveConfigPath()
	})
	return configPath, configPathErr
}

func resolveConfigPath() (string, error) {
	p := os.Getenv("INNGEST_CLI_CONFIG")
	if p == "" {
		return DefaultConfigPath(), nil
	}
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) || !strings.HasSuffix(clean, ".json") || slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..") {
		return "", fmt.Errorf("%w (got %q)", errInvalidConfigEnv, p)
	}
	return clean, nil
}

// Path returns the config file in use: INNGEST_CLI_CONFIG when set, otherwise
// DefaultConfigPath. An invalid INNGEST_CLI_CONFIG is an error.
func Path() (string, error) {
	return getConfigPath()
}

// Load reads the config file. Returns empty Config if file doesn't exist.
func Load() (*Config, error) {
	path, err := getConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	return &cfg, nil
}

// Save writes the config to disk with 0600 permissions.
func (c *Config) Save() error {
	path, err := getConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	data, err := jsonMarshalIndentFn(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing config file: %w", err)
	}
	return nil
}

// GetAPIKey returns the API key, preferring INNGEST_API_KEY env var over config.
func (c *Config) GetAPIKey() string {
	if v := os.Getenv("INNGEST_API_KEY"); v != "" {
		return v
	}
	return c.APIKey
}

// GetSigningKey returns the signing key, preferring INNGEST_SIGNING_KEY env var over config.
func (c *Config) GetSigningKey() string {
	if v := os.Getenv("INNGEST_SIGNING_KEY"); v != "" {
		return v
	}
	return c.SigningKey
}

// GetAPICredential returns the Bearer credential for the REST API:
// INNGEST_API_KEY > INNGEST_SIGNING_KEY > config api_key > config signing_key.
func (c *Config) GetAPICredential() string {
	if v := os.Getenv("INNGEST_API_KEY"); v != "" {
		return v
	}
	if v := os.Getenv("INNGEST_SIGNING_KEY"); v != "" {
		return v
	}
	if c.APIKey != "" {
		return c.APIKey
	}
	return c.SigningKey
}

// GetSigningKeyFallback returns the fallback signing key, preferring INNGEST_SIGNING_KEY_FALLBACK env var over config.
func (c *Config) GetSigningKeyFallback() string {
	if v := os.Getenv("INNGEST_SIGNING_KEY_FALLBACK"); v != "" {
		return v
	}
	return c.SigningKeyFallback
}

// GetEventKey returns the event key, preferring INNGEST_EVENT_KEY env var over config.
func (c *Config) GetEventKey() string {
	if v := os.Getenv("INNGEST_EVENT_KEY"); v != "" {
		return v
	}
	return c.EventKey
}

// GetAPIBaseURL returns the API base URL, defaulting to https://api.inngest.com.
func (c *Config) GetAPIBaseURL() string {
	if c.APIBaseURL != "" {
		return c.APIBaseURL
	}
	return DefaultAPIBaseURL
}

// GetEventAPIBaseURL returns the Event API host override, preferring
// INNGEST_EVENT_API_BASE_URL over config. Empty means the default host.
func (c *Config) GetEventAPIBaseURL() string {
	if v := os.Getenv("INNGEST_EVENT_API_BASE_URL"); v != "" {
		return v
	}
	return c.EventAPIBaseURL
}

// GetDevServerURL returns the dev server URL, defaulting to http://localhost:8288.
func (c *Config) GetDevServerURL() string {
	if c.DevServerURL != "" {
		return c.DevServerURL
	}
	return DefaultDevServerURL
}

// GetActiveEnv returns the active environment, defaulting to "production".
func (c *Config) GetActiveEnv() string {
	if c.ActiveEnv != "" {
		return c.ActiveEnv
	}
	return "production"
}

// IsConfigured reports whether an API credential or event key is available.
func (c *Config) IsConfigured() bool {
	return c.GetAPICredential() != "" || c.GetEventKey() != ""
}

// Redact masks a secret string, showing first 4 + **** + last 4 characters.
func Redact(s string) string {
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "****" + s[len(s)-4:]
}
