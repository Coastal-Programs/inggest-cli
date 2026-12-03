package commands

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewAuthCmd returns the "auth" command group.
func NewAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage authentication",
		Long:  "Log in, log out, and check authentication status for Inngest.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newAuthLoginCmd())
	cmd.AddCommand(newAuthLogoutCmd())
	cmd.AddCommand(newAuthStatusCmd())
	return cmd
}

// resolveSigningKey resolves the signing key from flag, env var, or interactive prompt.
// An empty result with a nil error means the caller supplied an API key instead.
func resolveSigningKey(flagValue string) (string, error) {
	key := flagValue
	if key == "" {
		key = os.Getenv("INNGEST_SIGNING_KEY")
	}
	if key == "" {
		if !isInteractive() {
			return "", clierr.Usagef("signing key required: use --signing-key flag or INNGEST_SIGNING_KEY env var")
		}
		var err error
		key, err = readSecret("Enter signing key: ")
		if err != nil {
			return "", err
		}
	}
	key = strings.TrimSpace(key)
	if err := validateSigningKey(key); err != nil {
		return "", clierr.Usagef("invalid signing key: %w", err)
	}
	return key, nil
}

func newAuthLoginCmd() *cobra.Command {
	var apiKey string
	var signingKey string
	var signingKeyFallback string
	var eventKey string

	cmd := &cobra.Command{
		Use:   "login",
		Args:  cobra.NoArgs,
		Short: "Authenticate with Inngest",
		Long: `Save your Inngest credentials to the CLI config.

Use an API key (--api-key or INNGEST_API_KEY; recommended for CLI, CI and AI agents,
create one under Settings → API keys) or a signing key (--signing-key or
INNGEST_SIGNING_KEY). An event key is optional and only needed for the Event API.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := state.Config

			if apiKey == "" {
				apiKey = os.Getenv("INNGEST_API_KEY")
			}
			apiKey = strings.TrimSpace(apiKey)

			var err error
			if apiKey == "" || signingKey != "" {
				signingKey, err = resolveSigningKey(signingKey)
				if err != nil {
					return err
				}
			}

			// Resolve event key: flag > env > prompt
			if eventKey == "" {
				eventKey = os.Getenv("INNGEST_EVENT_KEY")
			}
			if eventKey == "" && isInteractive() {
				eventKey, _ = readSecret("Enter event key (optional, press Enter to skip): ")
			}

			if apiKey != "" {
				cfg.APIKey = apiKey
			}
			if signingKey != "" {
				cfg.SigningKey = signingKey
			}
			if eventKey = strings.TrimSpace(eventKey); eventKey != "" {
				cfg.EventKey = eventKey
			}

			// Resolve signing key fallback: flag > env
			if signingKeyFallback == "" {
				signingKeyFallback = os.Getenv("INNGEST_SIGNING_KEY_FALLBACK")
			}
			if signingKeyFallback != "" {
				signingKeyFallback = strings.TrimSpace(signingKeyFallback)
				if err := validateSigningKey(signingKeyFallback); err != nil {
					return clierr.Usagef("invalid signing key fallback: %w", err)
				}
				cfg.SigningKeyFallback = signingKeyFallback
			}

			if err := cfg.Save(); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}

			return output.Print(loginResult(cfg), outFormat())
		},
	}

	cmd.Flags().StringVar(&apiKey, "api-key", "", "Inngest API key (recommended; Settings → API keys)")
	cmd.Flags().StringVar(&signingKey, "signing-key", "", "Inngest signing key")
	cmd.Flags().StringVar(&signingKeyFallback, "signing-key-fallback", "", "Inngest signing key fallback (for key rotation)")
	cmd.Flags().StringVar(&eventKey, "event-key", "", "Inngest event key (for sending events)")

	return cmd
}

// loginResult summarises the stored credentials with every secret redacted.
func loginResult(cfg *config.Config) map[string]string {
	result := map[string]string{"status": "authenticated"}
	for name, value := range map[string]string{
		"apiKey":             cfg.APIKey,
		"signingKey":         cfg.SigningKey,
		"signingKeyFallback": cfg.SigningKeyFallback,
		"eventKey":           cfg.EventKey,
	} {
		if value != "" {
			result[name] = config.Redact(value)
		}
	}
	return result
}

func newAuthLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Clear stored credentials",
		Long:  "Remove the API key, signing keys and event key from the CLI config.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := state.Config

			cfg.APIKey = ""
			cfg.SigningKey = ""
			cfg.SigningKeyFallback = ""
			cfg.EventKey = ""

			if err := cfg.Save(); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}

			return output.Print(map[string]string{
				"status":  "logged_out",
				"message": "Credentials cleared",
			}, outFormat())
		},
	}
}

// keySource names where a credential comes from: the env var wins over config.
func keySource(envVarValue, configValue, envVarLabel string) string {
	switch {
	case envVarValue != "" && configValue != "":
		return "env (" + envVarLabel + "; overrides config)"
	case envVarValue != "":
		return "env (" + envVarLabel + ")"
	case configValue != "":
		return sourceConfig
	}
	return ""
}

// populateKeyStatus adds a redacted key and its source to the result map.
func populateKeyStatus(result map[string]any, keyName, keyValue, envVarLabel, configValue string) {
	if keyValue == "" {
		result[keyName] = "not configured"
		return
	}
	result[keyName] = config.Redact(keyValue)
	result[keyName+"Source"] = keySource(os.Getenv(envVarLabel), configValue, envVarLabel)
}

// checkCredential validates the credential with GET /v2/account. A 403
// insufficient_scope means the key is valid but may not read the account.
func checkCredential(ctx context.Context, client *inngest.Client) (string, error) {
	_, err := client.GetAccount(ctx)
	if err == nil {
		return "credential accepted", nil
	}
	if apiErr, ok := inngest.AsAPIError(err); ok && apiErr.StatusCode == http.StatusForbidden && apiErr.Code == "insufficient_scope" {
		return "credential accepted (it lacks the account scope)", nil
	}
	return "", err
}

func newAuthStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show authentication status",
		Long: `Display the configured credentials (redacted), environment and API URLs, and
check the credential against the API. Exits 4 if the API rejects it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := state.Config
			credential := cfg.GetAPICredential()

			result := map[string]any{
				"authenticated": credential != "",
				"environment":   state.Env,
				"apiBaseUrl":    state.APIBaseURL,
				"devServerUrl":  state.DevServer,
			}
			populateKeyStatus(result, "apiKey", cfg.GetAPIKey(), "INNGEST_API_KEY", cfg.APIKey)
			populateKeyStatus(result, "signingKey", cfg.GetSigningKey(), "INNGEST_SIGNING_KEY", cfg.SigningKey)
			populateKeyStatus(result, "signingKeyFallback", cfg.GetSigningKeyFallback(), "INNGEST_SIGNING_KEY_FALLBACK", cfg.SigningKeyFallback)
			populateKeyStatus(result, "eventKey", cfg.GetEventKey(), "INNGEST_EVENT_KEY", cfg.EventKey)
			if state.APIBaseURL != config.DefaultAPIBaseURL {
				result["customApiUrl"] = true
			}

			var checkErr error
			if credential != "" && !state.DevMode {
				detail, err := checkCredential(cmd.Context(), newCloudClient())
				if err != nil {
					result["authenticated"] = false
					result["apiValidation"] = "failed"
					result["apiValidationError"] = err.Error()
					checkErr = err
				} else {
					result["apiValidation"] = "ok"
					result["apiValidationDetail"] = detail
				}
			}

			if err := output.Print(result, outFormat()); err != nil {
				return err
			}
			return checkErr
		},
	}
}

// isInteractiveFn is the function used to check if stdin is a terminal.
// Overridden in tests to simulate interactive/non-interactive modes.
var isInteractiveFn = func() bool {
	return term.IsTerminal(int(syscall.Stdin)) //nolint:unconvert // required for Windows compatibility
}

// isInteractive returns true if stdin is a terminal.
func isInteractive() bool {
	return isInteractiveFn()
}

// termReadPasswordFn wraps term.ReadPassword for test injection.
var termReadPasswordFn = term.ReadPassword

// readSecretFn is the function used to read a secret from the terminal.
// Overridden in tests to avoid requiring a real terminal.
var readSecretFn = defaultReadSecret

func defaultReadSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	bytes, err := termReadPasswordFn(int(syscall.Stdin)) //nolint:unconvert // required for Windows compatibility
	fmt.Fprintln(os.Stderr)                              // newline after hidden input
	if err != nil {
		return "", fmt.Errorf("failed to read input: %w", err)
	}
	return strings.TrimSpace(string(bytes)), nil
}

// readSecret prompts for a secret without echoing to terminal.
func readSecret(prompt string) (string, error) {
	return readSecretFn(prompt)
}

// validateSigningKey checks if the key is a valid Inngest signing key.
// Accepts two formats:
// 1. Inngest Cloud: starts with "signkey-" prefix (e.g. signkey-prod-xxx, signkey-test-xxx)
// 2. Self-hosted: valid hex string with even number of characters
func validateSigningKey(key string) error {
	if key == "" {
		return fmt.Errorf("signing key cannot be empty")
	}

	// Cloud format: signkey-{env}-{hex}
	if strings.HasPrefix(key, "signkey-") {
		// Strip the signkey-{env}- prefix and validate the hex portion
		parts := strings.SplitN(key, "-", 3)
		if len(parts) < 3 || parts[2] == "" {
			return fmt.Errorf("signing key must have format signkey-{env}-{hex}")
		}
		if len(parts[2])%2 != 0 {
			return fmt.Errorf("signing key hex portion must have even length")
		}
		if _, err := hex.DecodeString(parts[2]); err != nil {
			return fmt.Errorf("signing key hex portion is not valid hex: %w", err)
		}
		return nil
	}

	// Self-hosted format: raw hex string
	if len(key)%2 != 0 {
		return fmt.Errorf("signing key must be a signkey-* prefixed key (Inngest Cloud) or a hex string with even length (self-hosted)")
	}
	if _, err := hex.DecodeString(key); err != nil {
		return fmt.Errorf("signing key must be a signkey-* prefixed key (Inngest Cloud) or a valid hex string (self-hosted): %w", err)
	}

	return nil
}
