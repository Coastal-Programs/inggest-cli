package cli

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/commands"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

var (
	// Flag values
	outputFormat string
	flagFields   string
	flagEnv      string
	flagAPIURL   string
	flagDev      bool
	flagDevURL   string
	flagTimeout  time.Duration
)

// Execute runs the root command and returns the process exit code.
// Ctrl+C / SIGTERM cancel the command context so in-flight requests abort.
func Execute(version string) int {
	state.AppVersion = version
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := newRootCmd().ExecuteContext(ctx)
	if err == nil {
		return clierr.ExitOK
	}
	return reportError(ctx, err)
}

// reportError prints err to stderr in the active output format and returns
// its exit code.
func reportError(ctx context.Context, err error) int {
	exit := clierr.ExitCode(ctx, err)
	format, perr := output.ParseFormat(outputFormat)
	if perr != nil {
		format = output.FormatJSON
	}
	output.PrintError(output.ErrorInfo{
		Message:  err.Error(),
		Code:     clierr.Code(ctx, err),
		Status:   clierr.HTTPStatus(err),
		ExitCode: exit,
	}, format)
	return exit
}

func newRootCmd() *cobra.Command {
	configCmd := commands.NewConfigCmd()
	cmd := &cobra.Command{
		Use:   "inngest",
		Short: "CLI for Inngest — monitor, debug, and manage functions",
		Long: `inngest is a command-line interface for Inngest.

Monitor, debug, and manage your Inngest functions from the terminal.
Works with both Inngest Cloud and local dev server.

Output is JSON by default: lists print {"data": [...], "page": {...}} and errors
print {"error": {...}} to stderr. Exit codes: 0 ok, 1 error, 2 interrupted,
3 usage, 4 auth, 5 not found, 6 conflict, 7 rate limited, 8 network/timeout,
9 check failed.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			format, err := output.ParseFormat(outputFormat)
			if err != nil {
				return clierr.Usage(err)
			}
			output.SetFields(splitFields(flagFields))

			cfg, err := config.Load()
			if err != nil {
				return err
			}
			state.Config = cfg
			state.Output = string(format)
			state.Timeout = flagTimeout
			state.DevMode = flagDev
			if cmd == configCmd || cmd.Parent() == configCmd {
				// Config commands must be able to repair invalid saved URLs.
				return nil
			}

			// Resolve env: flag > config > default "production"
			state.Env = "production"
			if cfg.ActiveEnv != "" {
				state.Env = cfg.ActiveEnv
			}
			if flagEnv != "" {
				state.Env = flagEnv
			}

			// Resolve API base URL: flag > config > default
			state.APIBaseURL = cfg.GetAPIBaseURL()
			apiSource := "api_base_url"
			if flagAPIURL != "" {
				state.APIBaseURL, apiSource = flagAPIURL, "--api-url"
			}
			if err := validateBaseURL(apiSource, state.APIBaseURL); err != nil {
				return err
			}

			// Resolve dev server URL: flag > config > default
			state.DevServer = cfg.GetDevServerURL()
			devSource := "dev_server_url"
			if flagDevURL != "" {
				state.DevServer, devSource = flagDevURL, "--dev-url"
			}
			if err := validateBaseURL(devSource, state.DevServer); err != nil {
				return err
			}

			if eventURL := cfg.GetEventAPIBaseURL(); eventURL != "" {
				const eventURLEnv = "INNGEST_EVENT_API_BASE_URL"
				eventSource := "event_api_base_url"
				if os.Getenv(eventURLEnv) != "" {
					eventSource = eventURLEnv
				}
				if err := validateBaseURL(eventSource, eventURL); err != nil {
					return err
				}
			}

			return nil
		},
	}

	cmd.PersistentFlags().StringVarP(&outputFormat, "output", "o", "json", "Output format: json, text, table")
	cmd.PersistentFlags().StringVar(&flagFields, "fields", "", "Comma-separated keys to keep in each output item (e.g. id,status)")
	cmd.PersistentFlags().StringVarP(&flagEnv, "env", "e", "", "Target environment (production, staging, branch name)")
	cmd.PersistentFlags().StringVar(&flagAPIURL, "api-url", "", "Override API base URL (for self-hosted Inngest)")
	cmd.PersistentFlags().BoolVar(&flagDev, "dev", false, "Target local dev server instead of Inngest Cloud")
	cmd.PersistentFlags().StringVar(&flagDevURL, "dev-url", "", "Override dev server URL")
	cmd.PersistentFlags().DurationVar(&flagTimeout, "timeout", 30*time.Second, "Per-request timeout (e.g. 10s, 2m)")

	cmd.SetErr(os.Stderr)
	cmd.SetOut(os.Stdout)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return clierr.Usage(err)
	})

	// Register command groups
	cmd.AddCommand(commands.NewAuthCmd())
	cmd.AddCommand(commands.NewVersionCmd())
	cmd.AddCommand(configCmd)
	cmd.AddCommand(commands.NewDevCmd())
	cmd.AddCommand(commands.NewEventsCmd())
	cmd.AddCommand(commands.NewFunctionsCmd())
	cmd.AddCommand(commands.NewRunsCmd())
	cmd.AddCommand(commands.NewEnvCmd())
	cmd.AddCommand(commands.NewHealthCmd())
	cmd.AddCommand(commands.NewMetricsCmd())
	cmd.AddCommand(commands.NewBacklogCmd())
	cmd.AddCommand(commands.NewAppsCmd())
	cmd.AddCommand(commands.NewAPICmd())
	cmd.AddCommand(commands.NewCancellationsCmd())
	cmd.AddCommand(commands.NewSignalsCmd())
	cmd.AddCommand(commands.NewKeysCmd())
	cmd.AddCommand(commands.NewWebhooksCmd())
	cmd.AddCommand(commands.NewAccountCmd())
	cmd.AddCommand(commands.NewInsightsCmd())
	cmd.AddCommand(commands.NewSessionsCmd())
	cmd.AddCommand(commands.NewExperimentsCmd())
	cmd.AddCommand(commands.NewCommandsCmd())

	cmd.InitDefaultHelpCmd()
	cmd.InitDefaultCompletionCmd()
	wrapUsageErrors(cmd)

	return cmd
}

func validateBaseURL(source, value string) error {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return clierr.Usagef("invalid %s %q: use https://host", source, value)
	}
	return nil
}

// splitFields parses the --fields value.
func splitFields(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// wrapUsageErrors makes argument, unknown-subcommand and required-flag errors
// exit with the usage code. Setting Args on every command also stops cobra
// from returning its own unwrapped "unknown command" error.
func wrapUsageErrors(cmd *cobra.Command) {
	orig := cmd.Args
	cmd.Args = func(c *cobra.Command, args []string) error {
		var err error
		switch {
		case orig != nil:
			err = orig(c, args)
		case c.HasSubCommands() && len(args) > 0:
			err = fmt.Errorf("unknown command %q for %q", args[0], c.CommandPath())
		}
		if err == nil {
			err = c.ValidateRequiredFlags()
		}
		if err == nil {
			err = c.ValidateFlagGroups()
		}
		return clierr.Usage(err)
	}
	for _, sub := range cmd.Commands() {
		wrapUsageErrors(sub)
	}
}
