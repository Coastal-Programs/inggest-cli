package commands

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	sourceConfig  = "config"
	sourceDefault = "default"
)

// configKey describes one settable config key: its env var override (if any),
// whether it is secret, and how to read and write it.
type configKey struct {
	name   string
	envVar string
	secret bool
	get    func(*config.Config) string // effective value (env > config > default)
	stored func(*config.Config) *string
}

var configKeys = []configKey{
	{"api_key", "INNGEST_API_KEY", true, (*config.Config).GetAPIKey, func(c *config.Config) *string { return &c.APIKey }},
	{"signing_key", "INNGEST_SIGNING_KEY", true, (*config.Config).GetSigningKey, func(c *config.Config) *string { return &c.SigningKey }},
	{"signing_key_fallback", "INNGEST_SIGNING_KEY_FALLBACK", true, (*config.Config).GetSigningKeyFallback, func(c *config.Config) *string { return &c.SigningKeyFallback }},
	{"event_key", "INNGEST_EVENT_KEY", true, (*config.Config).GetEventKey, func(c *config.Config) *string { return &c.EventKey }},
	{"active_env", "", false, (*config.Config).GetActiveEnv, func(c *config.Config) *string { return &c.ActiveEnv }},
	{"api_base_url", "", false, (*config.Config).GetAPIBaseURL, func(c *config.Config) *string { return &c.APIBaseURL }},
	{"dev_server_url", "", false, (*config.Config).GetDevServerURL, func(c *config.Config) *string { return &c.DevServerURL }},
	{"event_api_base_url", "INNGEST_EVENT_API_BASE_URL", false, eventAPIBaseURLOrDefault, func(c *config.Config) *string { return &c.EventAPIBaseURL }},
}

func eventAPIBaseURLOrDefault(c *config.Config) string {
	if v := c.GetEventAPIBaseURL(); v != "" {
		return v
	}
	return "https://inn.gs"
}

func configKeyNames() []string {
	names := make([]string, len(configKeys))
	for i, k := range configKeys {
		names[i] = k.name
	}
	return names
}

func lookupConfigKey(name string) (configKey, error) {
	i := slices.IndexFunc(configKeys, func(k configKey) bool { return k.name == name })
	if i < 0 {
		return configKey{}, clierr.Usagef("unrecognized config key %q; valid keys: %s", name, strings.Join(configKeyNames(), ", "))
	}
	return configKeys[i], nil
}

// source reports where the effective value comes from; env vars win over config.
func (k configKey) source(cfg *config.Config) string {
	if k.envVar != "" && os.Getenv(k.envVar) != "" {
		return "env (" + k.envVar + ")"
	}
	if *k.stored(cfg) != "" {
		return sourceConfig
	}
	return sourceDefault
}

func (k configKey) display(cfg *config.Config, raw bool) string {
	v := k.get(cfg)
	if k.secret && v != "" && !raw {
		return config.Redact(v)
	}
	return v
}

// NewConfigCmd returns the "config" command group.
func NewConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage CLI configuration",
		Long:  "Show, get, and set Inngest CLI configuration values.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newConfigShowCmd())
	cmd.AddCommand(newConfigGetCmd())
	cmd.AddCommand(newConfigSetCmd())
	cmd.AddCommand(newConfigPathCmd())
	return cmd
}

type configEntry struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

func newConfigShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show all configuration values and where each comes from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := state.Config
			entries := make([]configEntry, len(configKeys))
			for i, k := range configKeys {
				entries[i] = configEntry{Key: k.name, Value: k.display(cfg, false), Source: k.source(cfg)}
			}
			return output.PrintList(entries, output.Page{}, outFormat(), nil)
		},
	}
}

func newConfigGetCmd() *cobra.Command {
	var raw bool

	cmd := &cobra.Command{
		Use:   "get <key>",
		Short: "Get a single configuration value",
		Long:  "Valid keys: " + strings.Join(configKeyNames(), ", "),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := lookupConfigKey(args[0])
			if err != nil {
				return err
			}
			cfg := state.Config
			return output.Print(configEntry{Key: k.name, Value: k.display(cfg, raw), Source: k.source(cfg)}, outFormat())
		},
	}
	cmd.Flags().BoolVar(&raw, "raw", false, "Show unredacted secret values")
	return cmd
}

func newConfigSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set a configuration value",
		Long:  "Valid keys: " + strings.Join(configKeyNames(), ", "),
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			k, err := lookupConfigKey(args[0])
			if err != nil {
				return err
			}
			value := strings.TrimSpace(args[1])
			if k.name == "signing_key" || k.name == "signing_key_fallback" {
				if err := validateSigningKey(value); err != nil {
					return clierr.Usagef("invalid signing key format: %v", err)
				}
			}

			cfg := state.Config
			*k.stored(cfg) = value
			if err := cfg.Save(); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}

			display := value
			if k.secret {
				display = config.Redact(value)
			}
			result := map[string]string{"status": "ok", "key": k.name, "value": display}
			if k.envVar != "" && os.Getenv(k.envVar) != "" {
				result["warning"] = k.envVar + " is set and overrides this value"
			}
			return output.Print(result, outFormat())
		},
	}
}

func newConfigPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the config file path (INNGEST_CLI_CONFIG when set)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.Path()
			if err != nil {
				return err
			}
			return output.Print(map[string]string{"path": path}, outFormat())
		},
	}
}
