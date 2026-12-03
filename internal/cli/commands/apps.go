package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewAppsCmd returns the "apps" command group.
func NewAppsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "List, inspect, and sync apps (SDK deployments)",
		Long:  "Apps are synced SDK deployments; each owns a set of functions. In the dev server the app ID is the app name.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newAppsListCmd())
	cmd.AddCommand(newAppsGetCmd())
	cmd.AddCommand(newAppsSyncCmd())
	cmd.AddCommand(newAppsSyncsCmd())
	return cmd
}

type appRow struct {
	Name      string
	ID        string
	Method    string
	Functions int
	SDK       string
	Synced    string
}

func appRows(apps []inngest.App) []appRow {
	rows := make([]appRow, len(apps))
	for i, app := range apps {
		row := appRow{Name: app.Name, ID: app.ID, Method: app.Method, Functions: app.FunctionCount}
		if s := app.LatestSync; s != nil {
			row.SDK = strings.Trim(s.SDKLanguage+"/"+s.SDKVersion, "/")
			if s.SyncedAt != nil {
				row.Synced = s.SyncedAt.Local().Format("2006-01-02 15:04")
			}
		}
		rows[i] = row
	}
	return rows
}

func newAppsListCmd() *cobra.Command {
	var archived bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List apps in the current environment",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			apps, err := newCloudClient().ListApps(cmd.Context(), archived)
			if err != nil {
				return fmt.Errorf("listing apps: %w", err)
			}
			return printList(apps, inngest.Page{}, appRows(apps))
		},
	}

	cmd.Flags().BoolVar(&archived, "archived", false, "List archived apps instead of active ones")
	return cmd
}

func newAppsGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <app-id>",
		Short: "Get app details including its latest sync",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := newCloudClient().GetApp(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("getting app: %w", err)
			}
			return output.Print(app, outFormat())
		},
	}
}

func newAppsSyncCmd() *cobra.Command {
	var serveURL string

	cmd := &cobra.Command{
		Use:   "sync <app-id>",
		Short: "Sync an app from its serve URL",
		Long: `Ask Inngest to re-fetch the app's functions from its SDK serve endpoint (e.g.
after a deploy). A failed sync prints the sync result and exits 1.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := newCloudClient().SyncApp(cmd.Context(), args[0], serveURL)
			if result != nil {
				if perr := output.Print(result, outFormat()); perr != nil {
					return perr
				}
			}
			if err != nil {
				return fmt.Errorf("syncing app: %w", err)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&serveURL, "url", "", "SDK serve URL, e.g. https://example.com/api/inngest (required)")
	_ = cmd.MarkFlagRequired("url")
	return cmd
}

func newAppsSyncsCmd() *cobra.Command {
	var pagination pageFlags

	cmd := &cobra.Command{
		Use:   "syncs <app-id> [sync-id]",
		Short: "List an app's sync history, or show one sync",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := pagination.options()
			if err != nil {
				return err
			}
			client := newCloudClient()
			if len(args) == 2 {
				sync, err := client.GetAppSync(cmd.Context(), args[0], args[1])
				if err != nil {
					return fmt.Errorf("getting sync: %w", err)
				}
				return output.Print(sync, outFormat())
			}
			syncs, page, err := client.ListAppSyncs(cmd.Context(), args[0], opts)
			if err != nil {
				return fmt.Errorf("listing syncs: %w", err)
			}
			return printList(syncs, page, nil)
		},
	}

	pagination.register(cmd, "Syncs")
	return cmd
}
