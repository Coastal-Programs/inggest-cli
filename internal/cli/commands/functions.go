package commands

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewFunctionsCmd returns the "functions" command group.
func NewFunctionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "functions",
		Aliases: []string{"fn"},
		Short:   "List, inspect, invoke, pause, replay and bulk-cancel functions",
		Long:    "Query and manage functions registered with Inngest Cloud or a local dev server.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newFunctionsListCmd())
	cmd.AddCommand(newFunctionsGetCmd())
	cmd.AddCommand(newFunctionsConfigCmd())
	cmd.AddCommand(newFunctionsInvokeCmd())
	cmd.AddCommand(newFunctionsPauseCmd(true))
	cmd.AddCommand(newFunctionsPauseCmd(false))
	cmd.AddCommand(newFunctionsReplayCmd())
	cmd.AddCommand(newFunctionsCancelRunsCmd())
	return cmd
}

// resolveFunction looks a function up directly when the app is known, or
// searches every app by slug or ID otherwise.
func resolveFunction(ctx context.Context, client *inngest.Client, ref, app string) (*inngest.Function, error) {
	if app != "" {
		return client.GetAppFunction(ctx, app, ref)
	}
	return client.GetFunction(ctx, ref)
}

func newFunctionsListCmd() *cobra.Command {
	var appFilter string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all functions with their triggers and config",
		Long:  "List every function across the environment's apps (one request per app).",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			var (
				functions []inngest.Function
				err       error
			)
			if appFilter != "" {
				functions, err = listOneAppFunctions(cmd.Context(), client, appFilter)
			} else {
				functions, err = client.ListFunctions(cmd.Context())
			}
			if err != nil {
				return fmt.Errorf("listing functions: %w", err)
			}
			return printList(functions, inngest.Page{}, functionRows(functions))
		},
	}

	cmd.Flags().StringVar(&appFilter, "app", "", "Only this app (SDK app ID)")
	return cmd
}

func listOneAppFunctions(ctx context.Context, client *inngest.Client, appID string) ([]inngest.Function, error) {
	app, err := client.GetApp(ctx, appID)
	if err != nil {
		return nil, err
	}
	functions, err := client.ListAppFunctions(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	for i := range functions {
		functions[i].App = app
	}
	return functions, nil
}

// functionRow is used for table output of functions list.
type functionRow struct {
	Name    string
	ID      string
	Trigger string
	App     string
	Status  string
}

func functionRows(functions []inngest.Function) []functionRow {
	rows := make([]functionRow, len(functions))
	for i, fn := range functions {
		var triggers []string
		for _, t := range fn.Triggers {
			triggers = append(triggers, t.Type+":"+t.Value)
		}
		appID := ""
		if fn.App != nil {
			appID = fn.App.ID
		}
		rows[i] = functionRow{
			Name:    fn.Name,
			ID:      fn.ID,
			Trigger: strings.Join(triggers, ", "),
			App:     appID,
			Status:  functionStatus(fn),
		}
	}
	return rows
}

func functionStatus(fn inngest.Function) string {
	switch {
	case fn.IsArchived:
		return "archived"
	case fn.IsPaused:
		return "paused"
	}
	return "active"
}

func newFunctionsGetCmd() *cobra.Command {
	var app string

	cmd := &cobra.Command{
		Use:   "get <function>",
		Short: "Get detailed function info",
		Long: `Fetch a function's triggers and configuration. With --app the function is read
directly (and an app-prefixed slug is accepted); without it every app is searched
by slug or ID.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			fn, err := resolveFunction(cmd.Context(), client, args[0], app)
			if err != nil {
				return fmt.Errorf("getting function: %w", err)
			}
			// A direct read returns only {"id"} for the app; fetch it so both lookups print the same app.
			if app != "" && fn.App != nil && fn.App.Name == "" {
				if fn.App, err = client.GetApp(cmd.Context(), fn.App.ID); err != nil {
					return fmt.Errorf("getting function app: %w", err)
				}
			}
			if outFormat() == output.FormatText && !output.HasFields() {
				printFunctionDetail(fn)
				return nil
			}
			return output.Print(fn, outFormat())
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the function (faster, exact lookup)")
	return cmd
}

func printFunctionDetail(fn *inngest.Function) {
	fmt.Printf("Name:        %s\n", fn.Name)
	fmt.Printf("ID:          %s\n", fn.ID)
	fmt.Printf("Slug:        %s\n", fn.Slug)
	fmt.Printf("Status:      %s\n", functionStatus(*fn))
	if fn.App != nil {
		fmt.Printf("App:         %s\n", firstNonEmpty(fn.App.Name, fn.App.ID))
	}
	if fn.FailureHandler != nil {
		fmt.Printf("On failure:  %s\n", fn.FailureHandler.Slug)
	}

	if len(fn.Triggers) > 0 {
		fmt.Printf("\nTriggers:\n")
		for _, t := range fn.Triggers {
			line := fmt.Sprintf("  - %s: %s", t.Type, t.Value)
			if t.Condition != "" {
				line += fmt.Sprintf(" (if %s)", t.Condition)
			}
			fmt.Println(line)
		}
	}

	if fn.Configuration != nil {
		fmt.Printf("\nConfiguration:\n")
		printConfiguration(fn.Configuration)
	}
}

// formatConfigLine creates a config line, appending the key suffix if key is non-empty.
func formatConfigLine(label, base, key string) string {
	line := fmt.Sprintf("  %-14s %s", label, base)
	if key != "" {
		line += fmt.Sprintf(" (key: %s)", key)
	}
	return line
}

func printConfiguration(cfg *inngest.FunctionConfiguration) {
	if cfg.Retries != nil {
		dflt := ""
		if cfg.Retries.IsDefault {
			dflt = " (default)"
		}
		fmt.Printf("  Retries:       %d%s\n", cfg.Retries.Value, dflt)
	}
	printConcurrency(cfg.Concurrency)
	if cfg.RateLimit != nil {
		fmt.Println(formatConfigLine("Rate Limit:", fmt.Sprintf("%d per %s", cfg.RateLimit.Limit, cfg.RateLimit.Period), cfg.RateLimit.Key))
	}
	if cfg.Debounce != nil {
		fmt.Println(formatConfigLine("Debounce:", cfg.Debounce.Period, cfg.Debounce.Key))
	}
	if cfg.Throttle != nil {
		fmt.Println(formatConfigLine("Throttle:", fmt.Sprintf("limit: %d, burst: %d, period: %s", cfg.Throttle.Limit, cfg.Throttle.Burst, cfg.Throttle.Period), cfg.Throttle.Key))
	}
	if cfg.EventsBatch != nil {
		fmt.Println(formatConfigLine("Events Batch:", fmt.Sprintf("maxSize: %d, timeout: %s", cfg.EventsBatch.MaxSize, cfg.EventsBatch.Timeout), cfg.EventsBatch.Key))
	}
	if cfg.Singleton != nil {
		fmt.Println(formatConfigLine("Singleton:", cfg.Singleton.Mode, cfg.Singleton.Key))
	}
	if cfg.Priority != "" {
		fmt.Printf("  Priority:      %s\n", cfg.Priority)
	}
	for _, c := range cfg.Cancellations {
		line := "on " + c.Event
		if c.Timeout != "" {
			line += ", timeout " + c.Timeout
		}
		if c.Condition != "" {
			line += ", if " + c.Condition
		}
		fmt.Println(formatConfigLine("Cancel:", line, ""))
	}
}

func printConcurrency(limits []inngest.ConcurrencyConfig) {
	if len(limits) == 0 {
		return
	}
	fmt.Printf("  Concurrency:\n")
	for _, c := range limits {
		limit, plan := 0, ""
		if c.Limit != nil {
			limit = c.Limit.Value
			if c.Limit.IsPlanLimit {
				plan = " (plan limit)"
			}
		}
		line := fmt.Sprintf("    - scope: %s, limit: %d%s", c.Scope, limit, plan)
		if c.Key != "" {
			line += fmt.Sprintf(", key: %s", c.Key)
		}
		fmt.Println(line)
	}
}

func newFunctionsConfigCmd() *cobra.Command {
	var app string

	cmd := &cobra.Command{
		Use:   "config <function>",
		Short: "Show function configuration (concurrency, throttle, singleton, retries, etc.)",
		Long:  "Fetch a function and show its flow-control configuration, cancellation triggers and failure handler.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fn, err := resolveFunction(cmd.Context(), newCloudClient(), args[0], app)
			if err != nil {
				return fmt.Errorf("getting function config: %w", err)
			}

			if outFormat() == output.FormatText && !output.HasFields() {
				if fn.Configuration == nil {
					fmt.Printf("No configuration for %s\n", fn.ID)
					return nil
				}
				fmt.Printf("Configuration for %s:\n\n", fn.ID)
				printConfiguration(fn.Configuration)
				return nil
			}
			return output.Print(map[string]any{
				"id":             fn.ID,
				"slug":           fn.Slug,
				"name":           fn.Name,
				"failureHandler": fn.FailureHandler,
				"configuration":  fn.Configuration,
			}, outFormat())
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the function")
	return cmd
}

func newFunctionsInvokeCmd() *cobra.Command {
	var (
		app            string
		data           string
		dataFile       string
		idempotencyKey string
		wait           bool
		waitTimeout    time.Duration
	)

	cmd := &cobra.Command{
		Use:   "invoke <function>",
		Short: "Invoke a function directly",
		Long: `Invoke a function with a JSON object as event data and print the run ID.

Data comes from --data or --data-file ("-" reads stdin). Reusing an
--idempotency-key returns the earlier run with "duplicate": true. --wait blocks
until the run finishes and exits 9 if it did not complete.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			ctx := cmd.Context()

			eventData, err := readObjectInput(data, dataFile)
			if err != nil {
				return err
			}
			fn, err := resolveFunction(ctx, client, args[0], app)
			if err != nil {
				return fmt.Errorf("resolving function: %w", err)
			}
			result, err := client.InvokeFunction(ctx, fn.App.ID, fn.ID, eventData, idempotencyKey)
			if err != nil {
				return fmt.Errorf("invoking function: %w", err)
			}
			if !wait {
				return output.Print(result, outFormat())
			}

			run, err := client.GetRun(ctx, result.RunID)
			if err != nil {
				return fmt.Errorf("getting run: %w", err)
			}
			if run, err = waitForRun(ctx, client, run, waitTimeout); err != nil {
				return err
			}
			if err := printRun(run); err != nil {
				return err
			}
			return runOutcome(run)
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the function (skips the lookup across apps)")
	cmd.Flags().StringVarP(&data, "data", "d", "", "Event data as a JSON object")
	cmd.Flags().StringVar(&dataFile, "data-file", "", `Read event data from a file ("-" for stdin)`)
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Deduplicate repeated invocations with the same key")
	cmd.Flags().BoolVar(&wait, "wait", false, "Poll until the run finishes and print it")
	cmd.Flags().DurationVar(&waitTimeout, "wait-timeout", 10*time.Minute, "Give up waiting after this long")
	return cmd
}

func newFunctionsPauseCmd(pause bool) *cobra.Command {
	var (
		app          string
		yes, dryRun  bool
		verb, action = "resume", "Resume"
	)
	if pause {
		verb, action = "pause", "Pause"
	}

	cmd := &cobra.Command{
		Use:   verb + " <function>...",
		Short: action + " one or more functions",
		Long: action + ` functions of one app. One function prints the updated function;
several use the bulk endpoint and print a result per function (exit 1 if any failed).`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun {
				return printDryRun(verb+" functions", map[string]any{"appId": app, "functionIds": args})
			}
			if err := confirm(yes, fmt.Sprintf("%s %d function(s) in app %s", verb, len(args), app)); err != nil {
				return err
			}
			client := newCloudClient()
			if len(args) == 1 {
				fn, err := client.SetFunctionPaused(cmd.Context(), app, args[0], pause)
				if err != nil {
					return fmt.Errorf("%s function: %w", verb, err)
				}
				return output.Print(fn, outFormat())
			}
			results, err := client.SetFunctionsPaused(cmd.Context(), app, args, pause)
			if err != nil {
				return fmt.Errorf("%s functions: %w", verb, err)
			}
			return printPauseResults(results, verb)
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the functions (required)")
	_ = cmd.MarkFlagRequired("app")
	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}

func printPauseResults(results []inngest.FunctionPauseResult, verb string) error {
	if err := printList(results, inngest.Page{}, nil); err != nil {
		return err
	}
	var failed []string
	for _, r := range results {
		if r.Error != nil {
			failed = append(failed, r.FunctionID+": "+r.Error.Message)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not %s %d of %d functions: %s", verb, len(failed), len(results), strings.Join(failed, "; "))
	}
	return nil
}

// replayStatuses are the run statuses a bulk replay accepts.
var replayStatuses = []string{"ALL", statusCompleted, statusFailed, statusCancelled, "SKIPPED_PAUSED"}

func replayStatusList(value string) ([]string, error) {
	statuses, err := upperList("status", splitCSV(value), replayStatuses)
	if err != nil {
		return nil, err
	}
	if len(statuses) == 0 || len(statuses) > 5 {
		return nil, clierr.Usagef("--status takes 1–5 statuses")
	}
	if len(statuses) > 1 && strings.Contains(strings.Join(statuses, ","), "ALL") {
		return nil, clierr.Usagef("--status ALL cannot be combined with other statuses")
	}
	return statuses, nil
}

// bulkRange parses the required --since and optional --until of a bulk action.
func bulkRange(since, until string) (time.Time, time.Time, error) {
	if since == "" {
		return time.Time{}, time.Time{}, clierr.Usagef("--since is required")
	}
	from, end, err := timeRange(since, until)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if end == nil {
		now := time.Now()
		end = &now
	}
	return from.UTC(), end.UTC(), nil
}

func newFunctionsReplayCmd() *cobra.Command {
	var (
		app, since, until, status, name string
		yes, dryRun                     bool
	)

	cmd := &cobra.Command{
		Use:   "replay <function>",
		Short: "Replay a function's runs from a time range",
		Long: `Bulk-replay the runs of one function queued between --since and --until.

--status picks which runs: ALL, COMPLETED, FAILED (default), CANCELLED or
SKIPPED_PAUSED. Replays are not idempotent: preview with --dry-run.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, end, err := bulkRange(since, until)
			if err != nil {
				return err
			}
			statuses, err := replayStatusList(status)
			if err != nil {
				return err
			}
			if name == "" {
				name = "inngest-cli replay " + time.Now().UTC().Format("2006-01-02 15:04:05")
			}
			input := inngest.ReplayInput{Name: name, From: from, Until: end, Statuses: statuses}
			if dryRun {
				return printDryRun("replay runs", map[string]any{"appId": app, "functionId": args[0], "replay": input})
			}
			if err := confirm(yes, fmt.Sprintf("replay %s runs of %s queued %s – %s", strings.Join(statuses, "/"), args[0],
				from.Format(time.RFC3339), end.Format(time.RFC3339))); err != nil {
				return err
			}
			replay, err := newCloudClient().CreateReplay(cmd.Context(), app, args[0], input)
			if err != nil {
				return fmt.Errorf("replaying runs: %w", err)
			}
			return output.Print(replay, outFormat())
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the function (required)")
	cmd.Flags().StringVar(&since, "since", "", "Start of the queued-at range: duration ago or RFC3339 (required)")
	cmd.Flags().StringVar(&until, "until", "", "End of the range: duration ago or RFC3339 (default now)")
	cmd.Flags().StringVar(&status, "status", statusFailed, "Run statuses to replay (comma-separated)")
	cmd.Flags().StringVar(&name, "name", "", "Replay name, 3–64 characters (default: timestamped)")
	_ = cmd.MarkFlagRequired("app")
	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}

func newFunctionsCancelRunsCmd() *cobra.Command {
	var (
		app, since, until, condition, name string
		yes, dryRun                        bool
	)

	cmd := &cobra.Command{
		Use:   "cancel-runs <function>",
		Short: "Cancel a function's runs from a time range",
		Long: `Bulk-cancel the runs of one function started between --since and --until,
optionally only those matching --if (an expression over the triggering event).
Cancellations are not reversible: preview with --dry-run.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, end, err := bulkRange(since, until)
			if err != nil {
				return err
			}
			input := inngest.CancellationInput{From: from, Until: end, If: condition, Name: name}
			if dryRun {
				return printDryRun("cancel runs", map[string]any{"appId": app, "functionId": args[0], "cancellation": input})
			}
			if err := confirm(yes, fmt.Sprintf("cancel runs of %s started %s – %s", args[0],
				from.Format(time.RFC3339), end.Format(time.RFC3339))); err != nil {
				return err
			}
			cancellation, err := newCloudClient().CancelFunctionRuns(cmd.Context(), app, args[0], input)
			if err != nil {
				return fmt.Errorf("cancelling runs: %w", err)
			}
			return output.Print(cancellation, outFormat())
		},
	}

	cmd.Flags().StringVar(&app, "app", "", "SDK app ID that owns the function (required)")
	cmd.Flags().StringVar(&since, "since", "", "Start of the range: duration ago or RFC3339 (required)")
	cmd.Flags().StringVar(&until, "until", "", "End of the range: duration ago or RFC3339 (default now)")
	cmd.Flags().StringVar(&condition, "if", "", `Only runs whose event matches, e.g. 'event.data.userId == "u_1"'`)
	cmd.Flags().StringVar(&name, "name", "", "A label for the cancellation")
	_ = cmd.MarkFlagRequired("app")
	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}
