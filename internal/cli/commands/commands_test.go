package commands

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// commandsTreeRoot builds a small command tree exercising every branch of
// describeCommand and describeFlags.
func commandsTreeRoot() *cobra.Command {
	noop := func(*cobra.Command, []string) error { return nil }
	root := &cobra.Command{Use: "tool", Short: "A test tool", RunE: noop}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().StringP("output", "o", "json", "Output format")
	root.PersistentFlags().Duration("timeout", 30*time.Second, "Request timeout")
	root.PersistentFlags().Bool("verbose", false, "Verbose logging")
	root.PersistentFlags().String("debug-token", "", "Internal")
	_ = root.PersistentFlags().MarkHidden("debug-token")
	root.Flags().Bool("root-local", false, "A local root flag (not global)")

	deploy := &cobra.Command{Use: "deploy <target>", Short: "Deploy a target", Aliases: []string{"ship", "push"}, RunE: noop}
	deploy.Flags().BoolP("force", "f", false, "Skip checks")
	deploy.Flags().String("region", "us", "Region")
	deploy.Flags().String("secret", "", "Hidden flag")
	_ = deploy.Flags().MarkHidden("secret")

	status := &cobra.Command{Use: "status", Short: "Show deploy status", RunE: noop}
	status.Flags().Int("tail", 10, "Lines to show")
	deploy.AddCommand(status)

	hidden := &cobra.Command{Use: "internal", Short: "Hidden", Hidden: true, RunE: noop}
	hidden.AddCommand(&cobra.Command{Use: "secret-child", RunE: noop})

	root.AddCommand(NewCommandsCmd(), deploy, hidden)
	root.SetHelpCommand(&cobra.Command{Use: "help [command]", Short: "Custom help", RunE: noop})
	return root
}

// commandsTreeFind returns the direct child of info named name.
func commandsTreeFind(t *testing.T, info commandInfo, name string) commandInfo {
	t.Helper()
	for _, c := range info.Commands {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("%s has no subcommand %q", info.Path, name)
	return commandInfo{}
}

func commandsTreeFlagNames(flags []flagInfo) string {
	names := make([]string, len(flags))
	for i, f := range flags {
		names[i] = f.Name
	}
	return strings.Join(names, ",")
}

func TestCommandsTree(t *testing.T) {
	output.SetFields(nil)
	got, err := runCmd(t, commandsTreeRoot(), "commands")
	if err != nil {
		t.Fatal(err)
	}
	var info commandInfo
	if err := json.Unmarshal([]byte(got), &info); err != nil {
		t.Fatalf("output is not a command tree: %v\n%s", err, got)
	}

	if info.Name != "tool" || info.Path != "tool" || info.Short != "A test tool" || info.Usage != "tool [flags]" || info.Aliases != nil {
		t.Errorf("root = %+v", info)
	}
	// The root lists its persistent (global) flags only, sorted, minus hidden ones.
	if names := commandsTreeFlagNames(info.Flags); names != "output,timeout,verbose" {
		t.Errorf("root flags = %s", names)
	}
	want := []flagInfo{
		{Name: "output", Shorthand: "o", Type: "string", Default: "json", Usage: "Output format"},
		{Name: "timeout", Type: "duration", Default: "30s", Usage: "Request timeout"},
		{Name: "verbose", Type: "bool", Default: "false", Usage: "Verbose logging"},
	}
	for i, f := range info.Flags {
		if i < len(want) && f != want[i] {
			t.Errorf("root flag %d = %+v, want %+v", i, f, want[i])
		}
	}

	// Hidden commands and help are skipped; commands are sorted by name.
	var names []string
	for _, c := range info.Commands {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "commands,deploy" {
		t.Fatalf("subcommands = %v", names)
	}

	cmds := commandsTreeFind(t, info, "commands")
	if cmds.Path != "tool commands" || cmds.Usage != "tool commands [flags]" || cmds.Flags != nil || cmds.Commands != nil ||
		cmds.Short != "Print every command and flag as a JSON tree" {
		t.Errorf("commands = %+v", cmds)
	}

	deploy := commandsTreeFind(t, info, "deploy")
	if deploy.Path != "tool deploy" || deploy.Usage != "tool deploy <target> [flags]" || deploy.Short != "Deploy a target" ||
		strings.Join(deploy.Aliases, ",") != "ship,push" {
		t.Errorf("deploy = %+v", deploy)
	}
	// Subcommands list only their own flags: no inherited globals, no hidden flags.
	if names := commandsTreeFlagNames(deploy.Flags); names != "force,region" {
		t.Errorf("deploy flags = %s", names)
	}
	if f := deploy.Flags[0]; f != (flagInfo{Name: "force", Shorthand: "f", Type: "bool", Default: "false", Usage: "Skip checks"}) {
		t.Errorf("force flag = %+v", f)
	}

	status := commandsTreeFind(t, deploy, "status")
	if status.Path != "tool deploy status" || status.Usage != "tool deploy status [flags]" || status.Commands != nil {
		t.Errorf("status = %+v", status)
	}
	if len(status.Flags) != 1 || status.Flags[0] != (flagInfo{Name: "tail", Type: "int", Default: "10", Usage: "Lines to show"}) {
		t.Errorf("status flags = %+v", status.Flags)
	}

	for _, hidden := range []string{`"internal"`, `"secret-child"`, `"help"`, `"debug-token"`, `"secret"`, `"root-local"`} {
		if strings.Contains(got, hidden) {
			t.Errorf("output must not mention %s:\n%s", hidden, got)
		}
	}
}

func TestCommandsTree_OmitsEmptyFields(t *testing.T) {
	output.SetFields(nil)
	root := &cobra.Command{Use: "bare"}
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(NewCommandsCmd())

	got, err := runCmd(t, root, "commands")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	if obj["name"] != "bare" || obj["path"] != "bare" || obj["usage"] != "bare" || obj["short"] != "" {
		t.Errorf("root = %v", obj)
	}
	for _, key := range []string{"aliases", "flags"} {
		if _, ok := obj[key]; ok {
			t.Errorf("empty %s must be omitted: %v", key, obj)
		}
	}
	subs, _ := obj["commands"].([]any)
	if len(subs) != 1 {
		t.Fatalf("commands = %v", obj["commands"])
	}
	sub, _ := subs[0].(map[string]any)
	if _, ok := sub["flags"]; ok || sub["name"] != "commands" {
		t.Errorf("commands entry = %v", sub)
	}
}

func TestCommandsTree_RejectsArgs(t *testing.T) {
	if _, err := runCmd(t, commandsTreeRoot(), "commands", "extra"); err == nil {
		t.Error("commands takes no arguments")
	}
}

func TestCommandsTree_Standalone(t *testing.T) {
	// Run on its own, "commands" is its own root.
	output.SetFields(nil)
	got, err := runCmd(t, NewCommandsCmd())
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["name"] != "commands" || obj["path"] != "commands" {
		t.Errorf("tree = %v", obj)
	}
}
