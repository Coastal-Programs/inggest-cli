package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewWebhooksCmd returns the "webhooks" command group.
func NewWebhooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "webhooks",
		Short: "List, create and update inbound webhooks",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newWebhooksListCmd())
	cmd.AddCommand(newWebhooksCreateCmd())
	cmd.AddCommand(newWebhooksUpdateCmd())
	return cmd
}

func newWebhooksListCmd() *cobra.Command {
	var pagination pageFlags

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List webhooks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireCloud("webhooks list"); err != nil {
				return err
			}
			opts, err := pagination.options()
			if err != nil {
				return err
			}
			hooks, page, err := newCloudClient().ListWebhooks(cmd.Context(), opts)
			if err != nil {
				return fmt.Errorf("listing webhooks: %w", err)
			}
			return printList(hooks, page, nil)
		},
	}

	pagination.register(cmd, "Webhooks")
	return cmd
}

// readTextFile reads a file ("-" for stdin); an empty path yields "".
func readTextFile(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := readInput("", path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(b)) == "" {
		return "", clierr.Usagef("%s is empty", path)
	}
	return string(b), nil
}

func newWebhooksCreateCmd() *cobra.Command {
	var name, transformFile, responseFile, events, filter string

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a webhook",
		Long: `Create a webhook from a JavaScript transform that maps each request to an event.
--events with --filter allow|deny restricts which event names it may produce.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireCloud("webhooks create"); err != nil {
				return err
			}
			transform, err := readTextFile(transformFile)
			if err != nil {
				return err
			}
			response, err := readTextFile(responseFile)
			if err != nil {
				return err
			}
			in := inngest.WebhookInput{Name: name, Transform: transform, Response: response}
			if in.EventFilter, err = eventFilter(events, filter); err != nil {
				return err
			}
			hook, err := newCloudClient().CreateWebhook(cmd.Context(), in)
			if err != nil {
				return fmt.Errorf("creating webhook: %w", err)
			}
			return output.Print(hook, outFormat())
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Webhook name (required)")
	cmd.Flags().StringVar(&transformFile, "transform-file", "", `File with the JavaScript transform ("-" for stdin; required)`)
	cmd.Flags().StringVar(&responseFile, "response-file", "", "File with the JavaScript that shapes the HTTP response")
	cmd.Flags().StringVar(&events, "events", "", "Event names the filter applies to (comma-separated)")
	cmd.Flags().StringVar(&filter, "filter", "allow", "Whether --events are allowed or denied: allow or deny")
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("transform-file")
	return cmd
}

func eventFilter(events, filter string) (*inngest.EventFilter, error) {
	mode := strings.ToUpper(filter)
	if mode != "ALLOW" && mode != "DENY" {
		return nil, clierr.Usagef("invalid --filter %q: use allow or deny", filter)
	}
	names := splitCSV(events)
	if len(names) == 0 {
		return nil, nil
	}
	return &inngest.EventFilter{Events: names, Filter: mode}, nil
}

func newWebhooksUpdateCmd() *cobra.Command {
	var name, transformFile string
	var yes, dryRun bool

	cmd := &cobra.Command{
		Use:   "update <webhook-id>",
		Short: "Rename a webhook or replace its transform",
		Long: `Rename a webhook or replace its transform.

Prompts for confirmation on a terminal; pass --yes in scripts or use --dry-run
to preview without updating.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireCloud("webhooks update"); err != nil {
				return err
			}
			if name == "" && transformFile == "" {
				return clierr.Usagef("pass --name and/or --transform-file")
			}
			transform, err := readTextFile(transformFile)
			if err != nil {
				return err
			}
			request := inngest.WebhookUpdate{Name: name, Transform: transform}
			if dryRun {
				return printDryRun("update webhook", request)
			}
			if err := confirm(yes, "update webhook "+args[0]); err != nil {
				return err
			}

			hook, err := newCloudClient().UpdateWebhook(cmd.Context(), args[0], request)
			if err != nil {
				return fmt.Errorf("updating webhook: %w", err)
			}
			return output.Print(hook, outFormat())
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "New name")
	cmd.Flags().StringVar(&transformFile, "transform-file", "", `File with the new JavaScript transform ("-" for stdin)`)
	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}
