package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewEnvCmd returns the "env" command group.
func NewEnvCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Manage environments",
		Long:  "List, inspect, create, archive and switch between Inngest environments.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newEnvListCmd())
	cmd.AddCommand(newEnvUseCmd())
	cmd.AddCommand(newEnvGetCmd())
	cmd.AddCommand(newEnvCreateCmd())
	cmd.AddCommand(newEnvArchiveCmd(true))
	cmd.AddCommand(newEnvArchiveCmd(false))
	return cmd
}

// envRow is used for table output of env list.
type envRow struct {
	Name     string
	Type     string
	ID       string
	Archived bool
	Active   string
}

func envRows(envs []inngest.Environment) []envRow {
	rows := make([]envRow, len(envs))
	for i, env := range envs {
		active := ""
		if strings.EqualFold(env.Name, state.Env) || env.ID == state.Env {
			active = "◀"
		}
		rows[i] = envRow{Name: env.Name, Type: env.Type, ID: env.ID, Archived: env.IsArchived, Active: active}
	}
	return rows
}

func newEnvListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all environments",
		Long:  "List the environments of the account that owns the configured key.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			envs, err := newCloudClient().ListEnvironments(cmd.Context())
			if err != nil {
				return fmt.Errorf("listing environments: %w", err)
			}
			return printList(envs, inngest.Page{}, envRows(envs))
		},
	}
}

func newEnvUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <name>",
		Short: "Set the active environment",
		Long: `Set the active environment in local config. Subsequent commands target it.
With a Cloud credential and without --dev, check the Cloud environment list.
A successful list with no match exits 5 without saving. If verification fails
(for example, because the key lacks environments:read:list or the network is
unavailable), print a warning to stderr and save the name as entered.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			cfg := state.Config
			if cfg.GetAPICredential() != "" && !state.DevMode {
				envs, err := newCloudClient().ListEnvironments(cmd.Context())
				switch {
				case errors.Is(err, context.Canceled):
					return fmt.Errorf("checking environment: %w", err)
				case err != nil:
					fmt.Fprintf(cmd.ErrOrStderr(), "Warning: could not verify environment %s: %v\n", name, err)
				default:
					env, err := inngest.FindEnvironment(envs, name)
					if err != nil {
						return fmt.Errorf("checking environment: %w", err)
					}
					name = env.Name
				}
			}
			previous := cfg.ActiveEnv
			cfg.ActiveEnv = name
			if err := cfg.Save(); err != nil {
				cfg.ActiveEnv = previous
				return fmt.Errorf("saving config: %w", err)
			}
			state.Env = name
			return output.Print(map[string]string{"status": "ok", "activeEnv": name}, outFormat())
		},
	}
}

func newEnvGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <name-or-id>",
		Short: "Get environment details",
		Long:  "Fetch environment details by name or ID.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := newCloudClient().GetEnvironment(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("getting environment: %w", err)
			}
			return output.Print(env, outFormat())
		},
	}
}

func newEnvCreateCmd() *cobra.Command {
	var id string

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := newCloudClient().CreateEnvironment(cmd.Context(), args[0], id)
			if err != nil {
				return fmt.Errorf("creating environment: %w", err)
			}
			return output.Print(env, outFormat())
		},
	}

	cmd.Flags().StringVar(&id, "id", "", "Environment ID/slug (default: derived from the name)")
	return cmd
}

func newEnvArchiveCmd(archive bool) *cobra.Command {
	var yes, dryRun bool
	verb := "unarchive"
	if archive {
		verb = "archive"
	}

	cmd := &cobra.Command{
		Use:   verb + " <name-or-id>",
		Short: upperFirst(verb) + " an environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			env, err := client.GetEnvironment(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("finding environment: %w", err)
			}
			if dryRun {
				return printDryRun(verb+" environment", map[string]any{"id": env.ID, "name": env.Name})
			}
			if archive {
				if err := confirm(yes, "archive environment "+env.Name); err != nil {
					return err
				}
			}
			updated, err := client.SetEnvironmentArchived(cmd.Context(), env.ID, archive)
			if err != nil {
				return fmt.Errorf("%s environment: %w", verb, err)
			}
			return output.Print(updated, outFormat())
		},
	}

	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}
