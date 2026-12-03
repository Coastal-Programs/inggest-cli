package commands

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// pageFlags are the --limit/--after flags of a single-page list command.
type pageFlags struct {
	limit int
	after string
}

func (p *pageFlags) register(cmd *cobra.Command, what string) {
	cmd.Flags().IntVar(&p.limit, "limit", 20, what+" per page (1–100)")
	cmd.Flags().StringVar(&p.after, "after", "", "Pagination cursor (page.cursor from the previous response)")
}

func (p *pageFlags) options() (inngest.ListOptions, error) {
	if p.limit < 1 || p.limit > 100 {
		return inngest.ListOptions{}, clierr.Usagef("--limit must be between 1 and 100")
	}
	return inngest.ListOptions{Limit: p.limit, Cursor: p.after}, nil
}

// rangeFlags are optional --since/--until flags.
type rangeFlags struct {
	since string
	until string
}

func (r *rangeFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&r.since, "since", "", "Start of time range: duration ago (24h) or RFC3339")
	cmd.Flags().StringVar(&r.until, "until", "", "End of time range: duration ago or RFC3339")
}

func (r *rangeFlags) timeRange() (inngest.TimeRange, error) {
	from, until, err := timeRange(r.since, r.until)
	return inngest.TimeRange{From: from, Until: until}, err
}

// NewSessionsCmd returns the "sessions" command group.
func NewSessionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Browse runs grouped by session (e.g. one conversation)",
		Long: `Sessions group runs that share a session key value. List the keys, the
sessions of a key, then the runs of one session.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newSessionsKeysCmd())
	cmd.AddCommand(newSessionsListCmd())
	cmd.AddCommand(newSessionsRunsCmd())
	return cmd
}

func newSessionsKeysCmd() *cobra.Command {
	var (
		search string
		page   pageFlags
	)
	cmd := &cobra.Command{
		Use:   "keys",
		Short: "List session keys",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := page.options()
			if err != nil {
				return err
			}
			keys, p, err := newCloudClient().ListSessionKeys(cmd.Context(), search, opts)
			if err != nil {
				return fmt.Errorf("listing session keys: %w", err)
			}
			return printList(keys, p, nil)
		},
	}
	cmd.Flags().StringVar(&search, "search", "", "Only keys containing this text")
	page.register(cmd, "Keys")
	return cmd
}

func newSessionsListCmd() *cobra.Command {
	var (
		search string
		page   pageFlags
		tr     rangeFlags
	)
	cmd := &cobra.Command{
		Use:   "list <session-key>",
		Short: "List the sessions of a key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := page.options()
			if err != nil {
				return err
			}
			r, err := tr.timeRange()
			if err != nil {
				return err
			}
			sessions, p, err := newCloudClient().ListSessions(cmd.Context(), args[0], search, r, opts)
			if err != nil {
				return fmt.Errorf("listing sessions: %w", err)
			}
			return printList(sessions, p, nil)
		},
	}
	cmd.Flags().StringVar(&search, "search", "", "Only sessions whose ID contains this text")
	page.register(cmd, "Sessions")
	tr.register(cmd)
	return cmd
}

func newSessionsRunsCmd() *cobra.Command {
	var (
		page pageFlags
		tr   rangeFlags
	)
	cmd := &cobra.Command{
		Use:   "runs <session-key> <session-id>",
		Short: "List the runs of one session",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := page.options()
			if err != nil {
				return err
			}
			r, err := tr.timeRange()
			if err != nil {
				return err
			}
			runs, p, err := newCloudClient().ListSessionRuns(cmd.Context(), args[0], args[1], r, opts)
			if err != nil {
				return fmt.Errorf("listing session runs: %w", err)
			}
			return printList(runs, p, nil)
		},
	}
	page.register(cmd, "Runs")
	tr.register(cmd)
	return cmd
}

// NewExperimentsCmd returns the "experiments" command group.
func NewExperimentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "experiments",
		Short: "List experiments and compare their variants",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newExperimentsListCmd())
	cmd.AddCommand(newExperimentsGetCmd())
	return cmd
}

func newExperimentsListCmd() *cobra.Command {
	var (
		app, function string
		page          pageFlags
		tr            rangeFlags
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List experiments, optionally for one app or function",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireAppForFunction(function, app); err != nil {
				return err
			}
			opts, err := page.options()
			if err != nil {
				return err
			}
			r, err := tr.timeRange()
			if err != nil {
				return err
			}
			experiments, p, err := newCloudClient().ListExperiments(cmd.Context(), app, function, r, opts)
			if err != nil {
				return fmt.Errorf("listing experiments: %w", err)
			}
			return printList(experiments, p, nil)
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "SDK app ID")
	cmd.Flags().StringVar(&function, "function", "", "SDK function ID (needs --app)")
	page.register(cmd, "Experiments")
	tr.register(cmd)
	return cmd
}

func newExperimentsGetCmd() *cobra.Command {
	var (
		app, function, variant string
		tr                     rangeFlags
	)
	cmd := &cobra.Command{
		Use:   "get <experiment-id>",
		Short: "Show an experiment's per-variant metrics",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := tr.timeRange()
			if err != nil {
				return err
			}
			detail, err := newCloudClient().GetExperiment(cmd.Context(), app, function, args[0], variant, r)
			if err != nil {
				return fmt.Errorf("getting experiment: %w", err)
			}
			return output.Print(detail, outFormat())
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "SDK app ID (required)")
	cmd.Flags().StringVar(&function, "function", "", "SDK function ID (required)")
	cmd.Flags().StringVar(&variant, "variant", "", "Only this variant")
	tr.register(cmd)
	_ = cmd.MarkFlagRequired("app")
	_ = cmd.MarkFlagRequired("function")
	return cmd
}
