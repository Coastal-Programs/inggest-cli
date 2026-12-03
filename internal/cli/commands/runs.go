package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewRunsCmd returns the "runs" command group.
func NewRunsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runs",
		Short: "List, inspect, wait for, cancel, replay and score function runs",
		Long:  "Query and manage function runs in Inngest Cloud or dev server.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newRunsListCmd())
	cmd.AddCommand(newRunsGetCmd())
	cmd.AddCommand(newRunsWaitCmd())
	cmd.AddCommand(newRunsTraceCmd())
	cmd.AddCommand(newRunsCancelCmd())
	cmd.AddCommand(newRunsReplayCmd())
	cmd.AddCommand(newRunsWatchCmd())
	cmd.AddCommand(newRunsJobsCmd())
	cmd.AddCommand(newRunsScoreCmd())
	return cmd
}

// Run statuses the commands branch on.
const (
	statusQueued    = "QUEUED"
	statusRunning   = "RUNNING"
	statusCompleted = "COMPLETED"
	statusFailed    = "FAILED"
	statusCancelled = "CANCELLED"
)

// maxPages bounds pagination to 5 000 runs at 100 runs per page.
const maxPages = 50

// runsFilter holds the filter flags shared by runs list, watch, metrics and backlog.
type runsFilter struct {
	status          string
	function        string
	app             string
	allowedStatuses []string
}

func (f *runsFilter) statuses() []string {
	if f.allowedStatuses != nil {
		return f.allowedStatuses
	}
	return inngest.RunStatuses
}

func (f *runsFilter) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.status, "status", "", "Filter by status (comma-separated: "+strings.Join(f.statuses(), ",")+")")
	cmd.Flags().StringVar(&f.function, "function", "", "Filter by SDK function ID (comma-separated; needs --app)")
	cmd.Flags().StringVar(&f.app, "app", "", "Filter by SDK app ID (comma-separated; the app name in the dev server)")
}

// apply validates the filter and copies it into opts.
func (f *runsFilter) apply(opts *inngest.ListRunsOptions) error {
	if err := requireAppForFunction(f.function, f.app); err != nil {
		return err
	}
	statuses, err := upperList("status", splitCSV(f.status), f.statuses())
	if err != nil {
		return err
	}
	opts.Status = statuses
	opts.FunctionIDs = splitCSV(f.function)
	opts.AppIDs = splitCSV(f.app)
	return nil
}

type runsListFlags struct {
	filter    runsFilter
	limit     int
	since     string
	until     string
	after     string
	order     string
	timeField string
	query     string
	deferred  string
	withOut   bool
	all       bool
}

func (f *runsListFlags) options() (inngest.ListRunsOptions, error) {
	if f.limit < 1 || f.limit > inngest.MaxRunsPageSize {
		return inngest.ListRunsOptions{}, clierr.Usagef("--limit must be between 1 and %d", inngest.MaxRunsPageSize)
	}
	opts := inngest.ListRunsOptions{
		First:               f.limit,
		After:               f.after,
		Query:               f.query,
		IncludeOutput:       f.withOut,
		IncludeDeferredFrom: true,
	}
	if err := f.filter.apply(&opts); err != nil {
		return opts, err
	}
	order, err := upperList("order", []string{f.order}, []string{"ASC", "DESC"})
	if err != nil {
		return opts, err
	}
	opts.Order = order[0]
	switch f.timeField {
	case "queuedAt", "startedAt", "endedAt":
		opts.TimeField = f.timeField
	default:
		return opts, clierr.Usagef("invalid --time-field %q: use queuedAt, startedAt or endedAt", f.timeField)
	}
	switch strings.ToLower(f.deferred) {
	case "":
	case "true", "false":
		v := strings.EqualFold(f.deferred, "true")
		opts.IsDeferred = &v
	default:
		return opts, clierr.Usagef("invalid --deferred %q: use true or false", f.deferred)
	}
	opts.From, opts.Until, err = timeRange(f.since, f.until)
	return opts, err
}

func newRunsListCmd() *cobra.Command {
	var f runsListFlags

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List recent function runs",
		Long: `List function runs with status, function and timing.

Filters are applied server-side. Paginate with --after using page.cursor from the
previous response, or pass --all to follow every page (up to 5 000 runs).
--query takes a CEL expression over event, output or error data, e.g.
  inngest runs list --query 'event.data.userId == "u_123"'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.options()
			if err != nil {
				return err
			}
			client := newCloudClient()
			if f.all {
				if !cmd.Flags().Changed("limit") {
					opts.First = inngest.MaxRunsPageSize
				}
				runs, page, err := paginateRuns(cmd.Context(), client, opts)
				if err != nil {
					return fmt.Errorf("listing runs: %w", err)
				}
				return printList(runs, page, runRows(runs))
			}
			page, err := client.ListRuns(cmd.Context(), opts)
			if err != nil {
				return fmt.Errorf("listing runs: %w", err)
			}
			return printList(page.Runs, page.Page, runRows(page.Runs))
		},
	}

	f.filter.register(cmd)
	cmd.Flags().IntVar(&f.limit, "limit", 20, "Runs per page (1–100; defaults to 100 with --all)")
	cmd.Flags().StringVar(&f.since, "since", "24h", "Start of time range: duration ago (1h, 30m) or RFC3339 timestamp")
	cmd.Flags().StringVar(&f.until, "until", "", "End of time range: duration ago or RFC3339 timestamp")
	cmd.Flags().StringVar(&f.after, "after", "", "Pagination cursor (page.cursor from the previous response)")
	cmd.Flags().StringVar(&f.order, "order", "DESC", "Sort direction: ASC or DESC")
	cmd.Flags().StringVar(&f.timeField, "time-field", "queuedAt", "Timestamp used for filtering and ordering: queuedAt, startedAt, endedAt")
	cmd.Flags().StringVar(&f.query, "query", "", "CEL expression filtering on event, output or error data")
	cmd.Flags().StringVar(&f.deferred, "deferred", "", "Only deferred (true) or non-deferred (false) runs")
	cmd.Flags().BoolVar(&f.withOut, "output-data", false, "Include each run's output (larger responses)")
	cmd.Flags().BoolVar(&f.all, "all", false, "Follow every page (up to 5 000 runs)")

	return cmd
}

// paginateRuns returns a continuation cursor only when it reaches the page cap.
func paginateRuns(ctx context.Context, client *inngest.Client, opts inngest.ListRunsOptions) ([]inngest.FunctionRun, inngest.Page, error) {
	all := []inngest.FunctionRun{}
	for range maxPages {
		page, err := client.ListRuns(ctx, opts)
		if err != nil {
			return nil, inngest.Page{}, err
		}
		all = append(all, page.Runs...)
		if !page.Page.HasMore || page.Page.Cursor == "" {
			return all, inngest.Page{}, nil
		}
		opts.After = page.Page.Cursor
	}
	fmt.Fprintf(os.Stderr, "Warning: stopped after %d pages (%d runs); continue with --after %s on 'runs list'.\n", maxPages, len(all), opts.After)
	return all, inngest.Page{HasMore: true, Cursor: opts.After}, nil
}

// runRow is used for table output.
type runRow struct {
	ID       string
	Status   string
	Function string
	Event    string
	Started  string
	Duration string
}

func runRows(runs []inngest.FunctionRun) []runRow {
	rows := make([]runRow, len(runs))
	for i, run := range runs {
		rows[i] = runRow{
			ID:       run.ID,
			Status:   run.Status,
			Function: runFunctionName(run),
			Event:    run.EventName,
			Started:  runStartedLabel(run),
			Duration: runDuration(run),
		}
	}
	return rows
}

func runDuration(run inngest.FunctionRun) string {
	switch {
	case run.DurationMs > 0:
		return (time.Duration(run.DurationMs) * time.Millisecond).String()
	case run.StartedAt != nil && run.EndedAt != nil:
		return run.EndedAt.Sub(*run.StartedAt).Round(time.Millisecond).String()
	case run.StartedAt != nil:
		return time.Since(*run.StartedAt).Round(time.Second).String() + "…"
	}
	return ""
}

func runStartedLabel(run inngest.FunctionRun) string {
	switch {
	case run.StartedAt != nil:
		return run.StartedAt.Local().Format("15:04:05")
	case run.QueuedAt != nil:
		return run.QueuedAt.Local().Format("15:04:05")
	}
	return ""
}

func runFunctionName(run inngest.FunctionRun) string {
	if run.Function != nil && run.Function.Name != "" {
		return run.Function.Name
	}
	return run.FunctionID
}

func newRunsGetCmd() *cobra.Command {
	var (
		wait        bool
		waitTimeout time.Duration
		noTrace     bool
	)

	cmd := &cobra.Command{
		Use:   "get <run-id>",
		Short: "Get full run details including trace",
		Long: `Fetch run metadata, output, and the step-by-step trace with timing.

With --wait the command blocks until the run finishes (up to --wait-timeout) and
exits 9 if it ended in any status other than COMPLETED.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			ctx := cmd.Context()

			run, err := client.GetRun(ctx, args[0])
			if err != nil {
				return fmt.Errorf("getting run: %w", err)
			}
			if wait {
				if run, err = waitForRun(ctx, client, run, waitTimeout); err != nil {
					return err
				}
			}

			if !noTrace && run.Trace == nil {
				trace, err := client.GetRunTrace(ctx, run.ID)
				switch {
				case err == nil:
					run.Trace = trace
				case inngest.IsNotFound(err):
					// Queued runs have no trace yet.
				default:
					return fmt.Errorf("getting run trace: %w", err)
				}
			}

			if err := printRun(run); err != nil {
				return err
			}
			if wait {
				return runOutcome(run)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&wait, "wait", false, "Poll until the run reaches a final status")
	cmd.Flags().DurationVar(&waitTimeout, "wait-timeout", 10*time.Minute, "Give up waiting after this long")
	cmd.Flags().BoolVar(&noTrace, "no-trace", false, "Skip fetching the trace")

	return cmd
}

// printRun prints one run: a detail view in text mode, JSON otherwise.
func printRun(run *inngest.FunctionRun) error {
	if outFormat() == output.FormatText && !output.HasFields() {
		printRunDetail(run)
		return nil
	}
	return output.Print(run, outFormat())
}

// runOutcome turns a finished run that did not complete into a check failure.
func runOutcome(run *inngest.FunctionRun) error {
	if strings.EqualFold(run.Status, statusCompleted) {
		return nil
	}
	return clierr.CheckFailedf("run %s ended with status %s", run.ID, run.Status)
}

func newRunsWaitCmd() *cobra.Command {
	var waitTimeout time.Duration

	cmd := &cobra.Command{
		Use:   "wait <run-id>...",
		Short: "Block until runs finish",
		Long: `Poll each run until it reaches a final status, then print them all.

Exits 9 if any run ended in a status other than COMPLETED. If --wait-timeout
passes first, prints the runs seen so far and exits 8.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			ctx := cmd.Context()
			runs := make([]inngest.FunctionRun, 0, len(args))
			var failed []string
			for _, id := range args {
				run, err := client.GetRun(ctx, id)
				if err != nil {
					return fmt.Errorf("getting run: %w", err)
				}
				if run, err = waitForRun(ctx, client, run, waitTimeout); err != nil {
					if run == nil {
						return err
					}
					runs = append(runs, *run)
					return errors.Join(err, printList(runs, inngest.Page{}, runRows(runs)))
				}
				runs = append(runs, *run)
				if runOutcome(run) != nil {
					failed = append(failed, run.ID+" ("+run.Status+")")
				}
			}
			if err := printList(runs, inngest.Page{}, runRows(runs)); err != nil {
				return err
			}
			if len(failed) > 0 {
				return clierr.CheckFailedf("runs did not complete: %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}

	cmd.Flags().DurationVar(&waitTimeout, "wait-timeout", 10*time.Minute, "Give up waiting after this long (per run)")
	return cmd
}

// waitForRun returns the last observed run on timeout.
// The dev server makes runs readable immediately after invoke (verified on v1.53.0).
func waitForRun(ctx context.Context, client *inngest.Client, run *inngest.FunctionRun, timeout time.Duration) (*inngest.FunctionRun, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	timedOut := func() error {
		return fmt.Errorf("timed out after %s waiting for run %s (last status %s): %w", timeout, run.ID, run.Status, context.DeadlineExceeded)
	}
	for !inngest.IsTerminalRunStatus(run.Status) {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return run, timedOut()
			}
			return nil, fmt.Errorf("waiting for run %s: %w", run.ID, ctx.Err())
		case <-time.After(pollInterval):
		}
		next, err := client.GetRun(ctx, run.ID)
		switch {
		case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			return run, timedOut()
		case err != nil:
			return nil, fmt.Errorf("waiting for run: %w", err)
		}
		run = next
	}
	return run, nil
}

func newRunsTraceCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "trace <run-id>",
		Short: "Show the step-by-step trace of a run",
		Long:  "Fetch the trace tree for a run: each step with its operation, status, timing, and (in JSON) input/output.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()

			trace, err := client.GetRunTrace(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("getting run trace: %w", err)
			}
			if trace == nil {
				return &inngest.APIError{StatusCode: 404, Code: "not_found", Message: "run " + args[0] + " has no trace yet"}
			}

			if outFormat() == output.FormatJSON || output.HasFields() {
				return output.Print(trace, outFormat())
			}
			printTraceSpan(trace, "")
			return nil
		},
	}
}

// detailField is one "Label: value" line of a text detail view; empty values are skipped.
type detailField struct {
	label string
	value string
}

func printDetailFields(fields []detailField) {
	for _, f := range fields {
		if f.value != "" {
			fmt.Printf("%-12s %s\n", f.label+":", f.value)
		}
	}
}

func formatLocalTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Local().Format(time.RFC3339)
}

func printRunDetail(run *inngest.FunctionRun) {
	fields := []detailField{
		{"Run ID", run.ID},
		{"Status", run.Status},
	}
	if run.Function != nil {
		fields = append(fields, detailField{"Function", fmt.Sprintf("%s (%s)", run.Function.Name, firstNonEmpty(run.Function.Slug, run.Function.ID))})
	}
	batch := ""
	if run.IsBatch {
		batch = firstNonEmpty(run.BatchID, "yes")
	}
	deferred := ""
	if run.DeferredFrom != nil {
		deferred = run.DeferredFrom.FunctionSlug
	}
	fields = append(fields,
		detailField{"App ID", run.AppID},
		detailField{"Event", run.EventName},
		detailField{"Event IDs", strings.Join(run.EventIDs, ", ")},
		detailField{"Queued", formatLocalTime(run.QueuedAt)},
		detailField{"Started", formatLocalTime(run.StartedAt)},
		detailField{"Ended", formatLocalTime(run.EndedAt)},
		detailField{"Duration", runDuration(*run)},
		detailField{"Batch", batch},
		detailField{"Cron", run.CronSchedule},
		detailField{"Deferred by", deferred},
	)
	printDetailFields(fields)

	if len(run.Output) > 0 {
		fmt.Printf("\nOutput:\n  %s\n", formatJSONInline(run.Output))
	}
	if run.Trace != nil {
		fmt.Printf("\nTrace:\n")
		printTraceSpan(run.Trace, "  ")
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// formatJSONInline compacts JSON for single-line display; non-JSON is returned as-is.
func formatJSONInline(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func printTraceSpan(span *inngest.RunTraceSpan, indent string) {
	label := span.Name
	if span.StepOp != "" {
		label = fmt.Sprintf("%s [%s]", span.Name, span.StepOp)
	}
	dur := ""
	switch {
	case span.DurationMs > 0:
		dur = fmt.Sprintf("%dms", span.DurationMs)
	case span.StartedAt != nil && span.EndedAt != nil:
		dur = span.EndedAt.Sub(*span.StartedAt).Round(time.Millisecond).String()
	}
	fmt.Printf("%s%-40s %-12s %s\n", indent, label, span.Status, dur)

	for i := range span.Children {
		printTraceSpan(&span.Children[i], indent+"  ")
	}
}

func newRunsCancelCmd() *cobra.Command {
	var yes, dryRun bool

	cmd := &cobra.Command{
		Use:   "cancel <run-id>",
		Short: "Cancel a running function",
		Long: `Cancel an in-progress function run. No further steps execute after cancellation.

Prompts for confirmation on a terminal; pass --yes in scripts. A run that already
ended or was already cancelled exits 6 (conflict).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			runID := args[0]
			if dryRun {
				return printDryRun("cancel run", map[string]string{"runId": runID})
			}
			if err := confirm(yes, "cancel run "+runID); err != nil {
				return err
			}

			id, err := newCloudClient().CancelRun(cmd.Context(), runID)
			if err != nil {
				return fmt.Errorf("cancelling run: %w", err)
			}
			return output.Print(map[string]any{"runId": id, "status": statusCancelled}, outFormat())
		},
	}

	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}

func newRunsReplayCmd() *cobra.Command {
	var fromStep, input string
	var yes, dryRun bool

	cmd := &cobra.Command{
		Use:     "replay <run-id>",
		Aliases: []string{"rerun"},
		Short:   "Replay a function run",
		Long: `Re-execute a function run with its original trigger and print the new run ID.

--from-step reruns from a step (its user-defined ID), reusing earlier step
results; --input replaces that step's input and must be a JSON array.

Prompts for confirmation on a terminal; pass --yes in scripts or use --dry-run
to preview without replaying.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, err := rerunFromStep(fromStep, input)
			if err != nil {
				return err
			}
			id := args[0]
			if dryRun {
				return printDryRun("replay run", map[string]any{"runId": id, "fromStep": from})
			}
			if err := confirm(yes, "replay run "+id); err != nil {
				return err
			}

			newRunID, err := newCloudClient().RerunRun(cmd.Context(), id, from)
			if err != nil {
				return fmt.Errorf("replaying run: %w", err)
			}
			return output.Print(map[string]any{"originalRunId": id, "runId": newRunID}, outFormat())
		},
	}

	cmd.Flags().StringVar(&fromStep, "from-step", "", "Rerun from this step ID")
	cmd.Flags().StringVar(&input, "input", "", "Replacement step input as a JSON array (needs --from-step)")
	addConfirmFlags(cmd, &yes, &dryRun)
	return cmd
}

func rerunFromStep(stepID, input string) (*inngest.RerunFromStep, error) {
	if stepID == "" {
		if input != "" {
			return nil, clierr.Usagef("--input needs --from-step")
		}
		return nil, nil
	}
	from := &inngest.RerunFromStep{StepID: stepID}
	if input != "" {
		var arr []json.RawMessage
		if err := json.Unmarshal([]byte(input), &arr); err != nil {
			return nil, clierr.Usagef("--input must be a JSON array, e.g. '[{\"id\": 1}]'")
		}
		from.Input = json.RawMessage(input)
	}
	return from, nil
}

// watchOverlap re-queries a little before the previous poll to absorb clock
// skew; already-printed (run, status) pairs are skipped.
const watchOverlap = 5 * time.Second

func newRunsWatchCmd() *cobra.Command {
	var (
		filter   runsFilter
		interval time.Duration
	)

	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Watch runs and their status changes in real time",
		Long: `Poll for runs and print each new run and each status change until Ctrl+C.

In JSON mode each change is one JSON line (NDJSON). Authentication failures and
permanent request errors stop the watch; other poll errors are reported on
stderr and the same time window is retried.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if interval < 500*time.Millisecond {
				return clierr.Usagef("--interval must be at least 500ms")
			}
			var opts inngest.ListRunsOptions
			if err := filter.apply(&opts); err != nil {
				return err
			}
			opts.First = inngest.MaxRunsPageSize
			opts.Order = "ASC"
			return watchRuns(cmd.Context(), newCloudClient(), opts, interval)
		},
	}

	filter.register(cmd)
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "Poll interval (at least 500ms)")
	return cmd
}

func watchRuns(ctx context.Context, client *inngest.Client, opts inngest.ListRunsOptions, interval time.Duration) error {
	fmt.Fprintln(os.Stderr, "Watching runs… (Ctrl+C to stop)")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	since := time.Now()
	printed := watchedRuns{}
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr, "Stopped.")
			return nil
		case <-ticker.C:
		}
		pollStart := time.Now()
		allSucceeded := true
		opts.From = since.Add(-watchOverlap)
	nextField:
		for _, field := range []string{"queuedAt", "startedAt", "endedAt"} {
			opts.TimeField = field
			opts.After = ""
			for range maxPages {
				page, err := client.ListRuns(ctx, opts)
				switch {
				case ctx.Err() != nil:
					return nil
				case isPermanentWatchError(err):
					return fmt.Errorf("watching runs: %w", err)
				case err != nil:
					fmt.Fprintf(os.Stderr, "Error polling runs: %v\n", err)
					allSucceeded = false
					continue nextField
				}
				if err := printRunChanges(page.Runs, printed, pollStart); err != nil {
					return err
				}
				if !page.Page.HasMore {
					continue nextField
				}
				if page.Page.Cursor == "" {
					fmt.Fprintf(os.Stderr, "Error polling runs: missing pagination cursor for %s\n", field)
					allSucceeded = false
					continue nextField
				}
				opts.After = page.Page.Cursor
			}
			fmt.Fprintf(os.Stderr, "Warning: stopped polling %s after %d pages; some runs may be missed.\n", field, maxPages)
		}
		if allSucceeded {
			since = pollStart
			printed.forgetBefore(since.Add(-watchOverlap))
		}
	}
}

func isPermanentWatchError(err error) bool {
	if inngest.IsAuthError(err) {
		return true
	}
	if apiErr, ok := inngest.AsAPIError(err); ok {
		switch apiErr.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusNotImplemented:
			return true
		}
	}
	return false
}

type watchedRun struct {
	status   string
	lastSeen time.Time
}

type watchedRuns map[string]watchedRun

func (runs watchedRuns) forgetBefore(cutoff time.Time) {
	maps.DeleteFunc(runs, func(_ string, run watchedRun) bool { return run.lastSeen.Before(cutoff) })
}

func printRunChanges(runs []inngest.FunctionRun, printed watchedRuns, pollStart time.Time) error {
	for _, run := range runs {
		previous, seen := printed[run.ID]
		printed[run.ID] = watchedRun{status: run.Status, lastSeen: pollStart}
		if seen && previous.status == run.Status {
			continue
		}
		if outFormat() == output.FormatJSON {
			if err := output.PrintLine(run); err != nil {
				return err
			}
			continue
		}
		fmt.Printf("[%s] %-12s %-40s %-30s %s\n",
			runStartedLabel(run), run.Status, runFunctionName(run), run.EventName, run.ID)
	}
	return nil
}

func newRunsJobsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "jobs <run-id>",
		Short: "List the queue items scheduled for a run",
		Long:  "Show the jobs still queued for a run (REST v1, so a signing key is required).",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jobs, err := newCloudClient().GetRunJobs(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("getting run jobs: %w", err)
			}
			return printList(jobs, inngest.Page{}, nil)
		},
	}
}

func newRunsScoreCmd() *cobra.Command {
	var name, value, step, experiment, variant, file string

	cmd := &cobra.Command{
		Use:   "score <run-id>",
		Short: "Record a score for a run",
		Long: `Record a named score against a run or one of its steps.

Pass --name and --value (a finite number or true/false), or --file with a JSON
array of up to 100 scores ("-" reads stdin), e.g.
  [{"name": "accuracy", "value": 0.92, "stepId": "grade"}]`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			scores, err := scoreInput(cmd, name, value, step, experiment, variant, file)
			if err != nil {
				return err
			}
			created, err := newCloudClient().CreateScores(cmd.Context(), args[0], scores)
			if err != nil {
				return fmt.Errorf("recording scores: %w", err)
			}
			return printList(created, inngest.Page{}, nil)
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Score name")
	cmd.Flags().StringVar(&value, "value", "", "Score value: a finite number or true/false")
	cmd.Flags().StringVar(&step, "step", "", "Step ID the score applies to")
	cmd.Flags().StringVar(&experiment, "experiment", "", "Experiment ID (needs --variant)")
	cmd.Flags().StringVar(&variant, "variant", "", "Experiment variant (needs --experiment)")
	cmd.Flags().StringVar(&file, "file", "", `JSON array of scores ("-" for stdin)`)
	return cmd
}

func scoreInput(cmd *cobra.Command, name, value, step, experiment, variant, file string) ([]inngest.Score, error) {
	flags := cmd.Flags()
	if flags.Changed("file") {
		if flags.Changed("name") || flags.Changed("value") {
			return nil, clierr.Usagef("use either --file or --name/--value, not both")
		}
		if flags.Changed("step") || flags.Changed("experiment") || flags.Changed("variant") {
			return nil, clierr.Usagef("--file cannot be combined with --step, --experiment, or --variant")
		}
		return readScoreFile(file)
	}
	if name == "" || !flags.Changed("value") {
		return nil, clierr.Usagef("pass --name and --value, or --file")
	}
	if flags.Changed("step") && flags.Changed("experiment") {
		return nil, clierr.Usagef("--step cannot be combined with --experiment; experiment scores must be run-scoped")
	}
	if (experiment == "") != (variant == "") {
		return nil, clierr.Usagef("--experiment and --variant go together")
	}
	decoded := scoreValue(json.RawMessage(value))
	if decoded == nil {
		return nil, clierr.Usagef("--value must be a number or true/false")
	}
	score := inngest.Score{Name: name, Value: decoded, StepID: step}
	if experiment != "" {
		score.Experiment = &inngest.ScoreExperiment{ID: experiment, Variant: variant}
	}
	return []inngest.Score{score}, nil
}

func readScoreFile(file string) ([]inngest.Score, error) {
	raw, err := readInput("", file)
	if err != nil {
		return nil, err
	}
	var scores []inngest.Score
	if err := json.Unmarshal(raw, &scores); err != nil {
		return nil, clierr.Usagef("--file must hold a JSON array of scores: %v", err)
	}
	if len(scores) == 0 || len(scores) > inngest.MaxScoresPerRequest {
		return nil, clierr.Usagef("--file must contain 1–%d scores, got %d", inngest.MaxScoresPerRequest, len(scores))
	}
	for i, score := range scores {
		if scoreValue(score.Value) == nil {
			return nil, clierr.Usagef("--file score %d: value must be a number or true/false", i+1)
		}
		if score.StepID != "" && score.Experiment != nil {
			return nil, clierr.Usagef("--file score %d: experiment scores must be run-scoped", i+1)
		}
	}
	return scores, nil
}

func scoreValue(v json.RawMessage) json.RawMessage {
	var probe any
	// JSON numbers decode as float64, with an error on overflow.
	if err := json.Unmarshal(v, &probe); err == nil {
		switch probe.(type) {
		case float64, bool:
			return v
		}
	}
	return nil
}
