package commands

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

// NewKeysCmd returns the "keys" command group.
func NewKeysCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keys",
		Short: "List event and signing keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newKeysListCmd())
	return cmd
}

func newKeysListCmd() *cobra.Command {
	var (
		keyType string
		reveal  bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the account's event and signing keys",
		Long:  "List keys with their secrets masked; --reveal prints them in full.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			types := []string{"event", "signing"}
			switch keyType {
			case "":
			case "event", "signing":
				types = []string{keyType}
			default:
				return clierr.Usagef("invalid --type %q: use event or signing", keyType)
			}
			client := newCloudClient()
			all := []inngest.Key{}
			for _, t := range types {
				keys, err := client.ListKeys(cmd.Context(), t)
				if err != nil {
					return fmt.Errorf("listing keys: %w", err)
				}
				all = append(all, keys...)
			}
			if !reveal {
				for i := range all {
					all[i].Key = config.Redact(all[i].Key)
				}
			}
			return printList(all, inngest.Page{}, nil)
		},
	}

	cmd.Flags().StringVar(&keyType, "type", "", "Only event or signing keys (default both)")
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Print the full key secrets")
	return cmd
}
