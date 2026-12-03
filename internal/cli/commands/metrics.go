package commands

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// Health check statuses.
const (
	checkOK   = "ok"
	checkFail = "fail"
	checkWarn = "warn"
	checkSkip = "skip"
)

type checkResult struct {
	Check  string `json:"check"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// NewHealthCmd returns the top-level "health" command.
func NewHealthCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "Run connectivity and configuration health checks",
		Long:  "Check the credential, event key, API reachability and dev server. Exits 9 if any check fails.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			results := healthChecks(cmd.Context(), newCloudClient())
			healthy := true
			for _, r := range results {
				healthy = healthy && r.Status != checkFail
			}

			if outFormat() == output.FormatJSON || output.HasFields() {
				if err := output.Print(map[string]any{"checks": results, "healthy": healthy}, outFormat()); err != nil {
					return err
				}
			} else {
				printHealthText(results, healthy)
			}
			if !healthy {
				return clierr.CheckFailedf("health check failed")
			}
			return nil
		},
	}
}

func healthChecks(ctx context.Context, client *inngest.Client) []checkResult {
	cfg := state.Config
	var results []checkResult

	switch {
	case state.DevMode:
		results = append(results, checkResult{"credential", checkSkip, "not needed for the dev server"})
	case cfg.GetAPICredential() != "":
		results = append(results, checkResult{"credential", checkOK, "configured"})
	default:
		results = append(results, checkResult{"credential", checkFail,
			"not configured — set INNGEST_API_KEY / INNGEST_SIGNING_KEY or run inngest auth login"})
	}

	switch {
	case state.DevMode:
		results = append(results, checkResult{"event_key", checkSkip, "not needed for the dev server"})
	case cfg.GetEventKey() != "":
		results = append(results, checkResult{"event_key", checkOK, "configured"})
	default:
		results = append(results, checkResult{"event_key", checkWarn, "not configured — needed for the Event API and send-batch"})
	}

	if state.DevMode {
		results = append(results, checkResult{"api", checkSkip, "dev mode"})
	} else if detail, err := checkCredential(ctx, client); err != nil {
		results = append(results, checkResult{"api", checkFail, err.Error()})
	} else {
		results = append(results, checkResult{"api", checkOK, "reachable, " + detail})
	}

	switch {
	case client.IsDevServerRunning(ctx):
		results = append(results, checkResult{"dev_server", checkOK, "reachable at " + state.DevServer})
	case state.DevMode:
		results = append(results, checkResult{"dev_server", checkFail, "not reachable at " + state.DevServer})
	default:
		results = append(results, checkResult{"dev_server", checkSkip, "not in dev mode and server not detected"})
	}
	return results
}

func printHealthText(results []checkResult, healthy bool) {
	icons := map[string]string{checkOK: "✓", checkFail: "✗", checkWarn: "!", checkSkip: "-"}
	for _, r := range results {
		fmt.Printf("  %s  %-15s %s\n", icons[r.Status], r.Check, r.Detail)
	}
	if healthy {
		fmt.Println("\nAll checks passed.")
	} else {
		fmt.Println("\nSome checks failed.")
	}
}

// runMetrics is the output of "inngest metrics". Rates are percentages of
// finished runs (completed, failed, cancelled, skipped).
type runMetrics struct {
	Period          string  `json:"period"`
	Total           int     `json:"total"`
	Queued          int     `json:"queued"`
	Running         int     `json:"running"`
	Paused          int     `json:"paused"`
	Completed       int     `json:"completed"`
	Failed          int     `json:"failed"`
	Cancelled       int     `json:"cancelled"`
	Skipped         int     `json:"skipped"`
	Finished        int     `json:"finished"`
	SuccessRate     float64 `json:"successRate"`
	FailureRate     float64 `json:"failureRate"`
	DurationSamples int     `json:"durationSamples"`
	P50Ms           int64   `json:"p50Ms"`
	P90Ms           int64   `json:"p90Ms"`
	P99Ms           int64   `json:"p99Ms"`
	Truncated       bool    `json:"truncated"`
}

// computeMetrics calculates run metrics from a list of runs.
func computeMetrics(runs []inngest.FunctionRun, period string, truncated bool) runMetrics {
	m := runMetrics{Period: period, Total: len(runs), Truncated: truncated}
	counts := map[string]*int{
		statusQueued: &m.Queued, statusRunning: &m.Running, "PAUSED": &m.Paused, statusCompleted: &m.Completed,
		statusFailed: &m.Failed, statusCancelled: &m.Cancelled, "SKIPPED": &m.Skipped,
	}
	var durations []int64
	for _, run := range runs {
		if n, ok := counts[run.Status]; ok {
			*n++
		}
		switch {
		case run.DurationMs > 0:
			durations = append(durations, int64(run.DurationMs))
		case run.StartedAt != nil && run.EndedAt != nil:
			durations = append(durations, run.EndedAt.Sub(*run.StartedAt).Milliseconds())
		}
	}

	m.Finished = m.Completed + m.Failed + m.Cancelled + m.Skipped
	if m.Finished > 0 {
		m.SuccessRate = percent(m.Completed, m.Finished)
		m.FailureRate = percent(m.Failed, m.Finished)
	}

	slices.Sort(durations)
	m.DurationSamples = len(durations)
	if len(durations) > 0 {
		pick := func(p float64) int64 { return durations[int(float64(len(durations)-1)*p)] }
		m.P50Ms, m.P90Ms, m.P99Ms = pick(0.5), pick(0.9), pick(0.99)
	}
	return m
}

// percent returns part/whole as a percentage rounded to one decimal place.
func percent(part, whole int) float64 {
	return math.Round(float64(part)/float64(whole)*1000) / 10
}

func printMetricsText(m runMetrics) {
	fmt.Printf("Metrics (last %s):\n\n", m.Period)
	fmt.Printf("  Total runs:    %d\n", m.Total)
	fmt.Printf("  Queued:        %d\n", m.Queued)
	fmt.Printf("  Running:       %d\n", m.Running)
	fmt.Printf("  Paused:        %d\n", m.Paused)
	fmt.Printf("  Completed:     %d\n", m.Completed)
	fmt.Printf("  Failed:        %d\n", m.Failed)
	fmt.Printf("  Cancelled:     %d\n", m.Cancelled)
	fmt.Printf("  Skipped:       %d\n", m.Skipped)
	fmt.Printf("  Success rate:  %.1f%% of %d finished\n", m.SuccessRate, m.Finished)
	fmt.Printf("  Failure rate:  %.1f%%\n", m.FailureRate)
	if m.DurationSamples > 0 {
		fmt.Printf("\n  Duration (%d samples):\n", m.DurationSamples)
		fmt.Printf("    P50:  %s\n", time.Duration(m.P50Ms)*time.Millisecond)
		fmt.Printf("    P90:  %s\n", time.Duration(m.P90Ms)*time.Millisecond)
		fmt.Printf("    P99:  %s\n", time.Duration(m.P99Ms)*time.Millisecond)
	}
	if m.Truncated {
		fmt.Printf("\n  Note: results truncated at %d runs. Use a shorter --since for complete metrics.\n", m.Total)
	}
}

// NewMetricsCmd returns the top-level "metrics" command.
func NewMetricsCmd() *cobra.Command {
	var (
		since  string
		filter runsFilter
	)

	cmd := &cobra.Command{
		Use:   "metrics",
		Short: "Show run counts, success/failure rates and duration percentiles",
		Long: `Query runs queued in the period and compute counts per status, success and
failure rates (percent of finished runs) and duration percentiles in milliseconds.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			from, err := parseSince("since", since)
			if err != nil {
				return err
			}
			opts := inngest.ListRunsOptions{First: inngest.MaxRunsPageSize, From: from}
			if err := filter.apply(&opts); err != nil {
				return err
			}
			runs, page, err := paginateRuns(cmd.Context(), newCloudClient(), opts)
			if err != nil {
				return fmt.Errorf("querying runs: %w", err)
			}

			m := computeMetrics(runs, since, page.HasMore)
			if outFormat() != output.FormatJSON && !output.HasFields() {
				printMetricsText(m)
				return nil
			}
			return output.Print(m, outFormat())
		},
	}

	cmd.Flags().StringVar(&since, "since", "24h", "Time period to query (e.g. 1h, 24h, 168h)")
	filter.register(cmd)
	return cmd
}

type backlogEntry struct {
	FunctionID string `json:"functionId"`
	Function   string `json:"function,omitempty"`
	AppID      string `json:"appId,omitempty"`
	Queued     int    `json:"queued"`
	Running    int    `json:"running"`
	Total      int    `json:"total"`
}

// groupRunsByFunction groups runs by app and function ID, busiest first.
func groupRunsByFunction(runs []inngest.FunctionRun) []backlogEntry {
	counts := map[string]*backlogEntry{}
	var order []string
	for _, run := range runs {
		key := run.AppID + "/" + run.FunctionID
		entry, ok := counts[key]
		if !ok {
			entry = &backlogEntry{FunctionID: run.FunctionID, AppID: run.AppID}
			if run.Function != nil {
				entry.Function = run.Function.Name
			}
			counts[key] = entry
			order = append(order, key)
		}
		switch run.Status {
		case statusRunning:
			entry.Running++
		case statusQueued:
			entry.Queued++
		}
		entry.Total++
	}

	entries := make([]backlogEntry, len(order))
	for i, key := range order {
		entries[i] = *counts[key]
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Total > entries[j].Total })
	return entries
}

// NewBacklogCmd returns the top-level "backlog" command.
func NewBacklogCmd() *cobra.Command {
	var since string
	filter := runsFilter{allowedStatuses: []string{statusQueued, statusRunning}}

	cmd := &cobra.Command{
		Use:   "backlog",
		Short: "Show queued and running runs per function",
		Long:  "Count runs that are QUEUED or RUNNING (queued within --since), grouped by function.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			from, err := parseSince("since", since)
			if err != nil {
				return err
			}
			opts := inngest.ListRunsOptions{First: inngest.MaxRunsPageSize, From: from}
			if err := filter.apply(&opts); err != nil {
				return err
			}
			if len(opts.Status) == 0 {
				opts.Status = filter.statuses()
			}
			runs, page, err := paginateRuns(cmd.Context(), newCloudClient(), opts)
			if err != nil {
				return fmt.Errorf("querying runs: %w", err)
			}
			entries := groupRunsByFunction(runs)
			return printList(entries, page, nil)
		},
	}

	cmd.Flags().StringVar(&since, "since", "24h", "Only runs queued within this period (e.g. 1h, 24h)")
	filter.register(cmd)
	return cmd
}
