package commands

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewAccountCmd returns the "account" command group.
func NewAccountCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account",
		Short: "Show the account and its usage",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "get",
		Short: "Show the account that owns the credential",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			account, err := newCloudClient().GetAccount(cmd.Context())
			if err != nil {
				return fmt.Errorf("getting account: %w", err)
			}
			return output.Print(account, outFormat())
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "usage",
		Short: "Show executions and limits for the current billing period",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			usage, err := newCloudClient().GetAccountUsage(cmd.Context())
			if err != nil {
				return fmt.Errorf("getting usage: %w", err)
			}
			return output.Print(usage, outFormat())
		},
	})
	return cmd
}
