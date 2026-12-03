package commands

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// commandInfo describes one command for "inngest commands".
type commandInfo struct {
	Name     string        `json:"name"`
	Path     string        `json:"path"`
	Usage    string        `json:"usage"`
	Short    string        `json:"short"`
	Aliases  []string      `json:"aliases,omitempty"`
	Flags    []flagInfo    `json:"flags,omitempty"`
	Commands []commandInfo `json:"commands,omitempty"`
}

type flagInfo struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default,omitempty"`
	Usage     string `json:"usage"`
}

// NewCommandsCmd returns "commands", which prints the command tree as JSON so
// agents can discover every command and flag in one call.
func NewCommandsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "commands",
		Short: "Print every command and flag as a JSON tree",
		Long: `Print the full command tree with each command's usage, aliases and flags.
The root lists the global flags; each command lists only the flags it defines.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root := cmd.Root()
			info := describeCommand(root, root.PersistentFlags())
			return output.Print(info, output.FormatJSON)
		},
	}
}

func describeCommand(c *cobra.Command, flags *pflag.FlagSet) commandInfo {
	info := commandInfo{
		Name:    c.Name(),
		Path:    c.CommandPath(),
		Usage:   c.UseLine(),
		Short:   c.Short,
		Aliases: c.Aliases,
		Flags:   describeFlags(flags),
	}
	for _, sub := range c.Commands() {
		if sub.Hidden || sub.Name() == "help" {
			continue
		}
		info.Commands = append(info.Commands, describeCommand(sub, sub.LocalFlags()))
	}
	return info
}

func describeFlags(flags *pflag.FlagSet) []flagInfo {
	var out []flagInfo
	flags.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		out = append(out, flagInfo{
			Name:      f.Name,
			Shorthand: f.Shorthand,
			Type:      f.Value.Type(),
			Default:   f.DefValue,
			Usage:     f.Usage,
		})
	})
	return out
}
