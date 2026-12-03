package commands

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewDevCmd returns the "dev" command group for interacting with the local dev server.
func NewDevCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dev",
		Short: "Interact with the local Inngest dev server",
		Long: `Commands for the local Inngest dev server (default localhost:8288). No cloud auth
is needed or sent. Requires dev server v1.50.0 or later (npx inngest-cli@latest dev).

Every cloud command also works against the dev server with the global --dev flag
(e.g. "inngest runs list --dev"); this group is a shorthand for the common ones.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newDevStatusCmd())
	cmd.AddCommand(newDevFunctionsCmd())
	cmd.AddCommand(newDevRunsCmd())
	cmd.AddCommand(newDevSendCmd())
	cmd.AddCommand(newDevInvokeCmd())
	cmd.AddCommand(newDevEventsCmd())
	return cmd
}

func newDevClient() *inngest.Client {
	return inngest.NewClient(inngest.ClientOptions{
		DevServerURL: state.DevServer,
		DevMode:      true,
		UserAgent:    "inngest-cli/" + state.AppVersion,
		Timeout:      state.Timeout,
	})
}

func newDevStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check if the local dev server is running (exits 9 when it is not)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := newDevClient().GetDevInfo(cmd.Context())
			var netErr *url.Error
			switch {
			case errors.As(err, &netErr):
				// Transport failure: nothing is listening.
				if perr := output.Print(map[string]any{
					"status":  "offline",
					"url":     state.DevServer,
					"message": "Dev server is not reachable. Start it with: npx inngest-cli@latest dev",
				}, outFormat()); perr != nil {
					return perr
				}
				return clierr.CheckFailedf("dev server is not reachable at %s", state.DevServer)
			case err != nil:
				// Something answered but not like a dev server (wrong port, bad JSON).
				return fmt.Errorf("fetching dev server info: %w", err)
			}

			return output.Print(map[string]any{
				"status":    "online",
				"url":       state.DevServer,
				"version":   info.Version,
				"functions": len(info.Functions),
			}, outFormat())
		},
	}
}

func newDevFunctionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "functions",
		Short: "List functions registered with the dev server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			functions, err := newDevClient().ListFunctions(cmd.Context())
			if err != nil {
				return fmt.Errorf("querying functions: %w", err)
			}
			return printList(functions, inngest.Page{}, functionRows(functions))
		},
	}
}

func newDevRunsCmd() *cobra.Command {
	var (
		limit  int
		since  string
		filter runsFilter
	)

	cmd := &cobra.Command{
		Use:   "runs",
		Short: "List recent function runs from the dev server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > inngest.MaxRunsPageSize {
				return clierr.Usagef("--limit must be between 1 and %d", inngest.MaxRunsPageSize)
			}
			from, err := parseSince("since", since)
			if err != nil {
				return err
			}
			opts := inngest.ListRunsOptions{First: limit, From: from}
			if err := filter.apply(&opts); err != nil {
				return err
			}
			page, err := newDevClient().ListRuns(cmd.Context(), opts)
			if err != nil {
				return fmt.Errorf("querying runs: %w", err)
			}
			return printList(page.Runs, page.Page, runRows(page.Runs))
		},
	}

	cmd.Flags().IntVar(&limit, "limit", 20, "Runs per page (1–100)")
	cmd.Flags().StringVar(&since, "since", "1h", "Show runs since this duration ago (e.g. 1h, 30m, 24h)")
	filter.register(cmd)
	return cmd
}

func newDevSendCmd() *cobra.Command {
	var f sendEventFlags

	cmd := &cobra.Command{
		Use:   "send <event-name>",
		Short: "Send an event to the dev server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.send(cmd, newDevClient(), args[0])
		},
	}

	f.register(cmd)
	return cmd
}

func newDevInvokeCmd() *cobra.Command {
	var app, data, dataFile string

	cmd := &cobra.Command{
		Use:   "invoke <function>",
		Short: "Invoke a function on the dev server",
		Long:  "Invoke a function by slug or ID and print the run ID. In the dev server the app ID is the app name.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newDevClient()
			payload, err := readObjectInput(data, dataFile)
			if err != nil {
				return err
			}
			fn, err := resolveFunction(cmd.Context(), client, args[0], app)
			if err != nil {
				return fmt.Errorf("resolving function: %w", err)
			}
			result, err := client.InvokeFunction(cmd.Context(), fn.App.ID, fn.ID, payload, "")
			if err != nil {
				return fmt.Errorf("invoking function: %w", err)
			}
			return output.Print(result, outFormat())
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "App name that owns the function")
	cmd.Flags().StringVarP(&data, "data", "d", "", "Event data as a JSON object")
	cmd.Flags().StringVar(&dataFile, "data-file", "", `Read event data from a file ("-" for stdin)`)
	return cmd
}

func newDevEventsCmd() *cobra.Command {
	var f eventsListFlags

	cmd := &cobra.Command{
		Use:   "events",
		Short: "List recent events from the dev server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.options()
			if err != nil {
				return err
			}
			events, page, err := newDevClient().ListEvents(cmd.Context(), opts)
			if err != nil {
				return fmt.Errorf("querying events: %w", err)
			}
			return printList(events, page, eventRows(events))
		},
	}

	cmd.Flags().IntVar(&f.limit, "limit", 0, "Events per page: 1–50, or 1–5 with --payload (default 20)")
	cmd.Flags().StringVar(&f.names, "name", "", "Exact event names (comma-separated)")
	cmd.Flags().StringVar(&f.since, "since", "", "Only events received within this duration (default 1h)")
	cmd.Flags().StringVar(&f.cursor, "after", "", "Pagination cursor (page.cursor from the previous response)")
	cmd.Flags().BoolVar(&f.payload, "payload", false, "Include each event's stored JSON")
	return cmd
}
