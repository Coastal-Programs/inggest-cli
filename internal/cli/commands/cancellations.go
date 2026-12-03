package commands

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewCancellationsCmd returns the "cancellations" command group.
func NewCancellationsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cancellations",
		Short: "List and delete bulk cancellations",
		Long: `Bulk cancellations (created with "functions cancel-runs") keep matching runs
until deleted. These are REST v1 endpoints, so a signing key is required.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newCancellationsListCmd())
	cmd.AddCommand(newCancellationsDeleteCmd())
	return cmd
}

func newCancellationsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List bulk cancellations",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireCloud("cancellations list"); err != nil {
				return err
			}
			cancellations, err := newCloudClient().ListCancellations(cmd.Context())
			if err != nil {
				return fmt.Errorf("listing cancellations: %w", err)
			}
			return printList(cancellations, inngest.Page{}, nil)
		},
	}
}

func newCancellationsDeleteCmd() *cobra.Command {
	var yes, dryRun bool

	cmd := &cobra.Command{
		Use:   "delete <cancellation-id>",
		Short: "Delete a bulk cancellation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireCloud("cancellations delete"); err != nil {
				return err
			}
			if dryRun {
				return printDryRun("delete cancellation", map[string]string{"id": args[0]})
			}
			if err := confirm(yes, "delete cancellation "+args[0]); err != nil {
				return err
			}
			if err := newCloudClient().DeleteCancellation(cmd.Context(), args[0]); err != nil {
				return fmt.Errorf("deleting cancellation: %w", err)
			}
			return output.Print(map[string]any{"id": args[0], "deleted": true}, outFormat())
		},
	}

	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}

// NewSignalsCmd returns the "signals" command group.
func NewSignalsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "signals",
		Short: "Send signals to runs waiting on step.waitForSignal",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newSignalsSendCmd())
	return cmd
}

func newSignalsSendCmd() *cobra.Command {
	var data, dataFile string

	cmd := &cobra.Command{
		Use:   "send <signal>",
		Short: "Resume the run waiting on a signal",
		Long: `Send data to the run waiting on <signal> (step.waitForSignal) and print its run ID.
Exits 5 when no run is waiting. In Cloud, this REST v1 endpoint requires a signing key.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			payload, err := readJSONInput(data, dataFile)
			if err != nil {
				return err
			}
			runID, err := newCloudClient().SendSignal(cmd.Context(), args[0], payload)
			if err != nil {
				return fmt.Errorf("sending signal: %w", err)
			}
			return output.Print(map[string]any{"signal": args[0], "runId": runID}, outFormat())
		},
	}

	cmd.Flags().StringVarP(&data, "data", "d", "", "Signal data as JSON")
	cmd.Flags().StringVar(&dataFile, "data-file", "", `Read signal data from a file ("-" for stdin)`)
	return cmd
}
