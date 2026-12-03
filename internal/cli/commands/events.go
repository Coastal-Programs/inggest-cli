package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewEventsCmd returns the "events" command group.
func NewEventsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "events",
		Short: "Send and query events",
		Long:  "Send events and query event history from Inngest Cloud (or dev server with --dev).",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newEventsSendCmd())
	cmd.AddCommand(newEventsSendBatchCmd())
	cmd.AddCommand(newEventsGetCmd())
	cmd.AddCommand(newEventsListCmd())
	cmd.AddCommand(newEventsTypesCmd())
	return cmd
}

// parseEventTS accepts Unix milliseconds or an RFC3339 timestamp.
func parseEventTS(value string) (int64, error) {
	if value == "" {
		return time.Now().UnixMilli(), nil
	}
	if ms, err := strconv.ParseInt(value, 10, 64); err == nil {
		return ms, nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return 0, clierr.Usagef("invalid --ts %q: use Unix milliseconds or an RFC3339 timestamp", value)
	}
	return t.UnixMilli(), nil
}

// sendEventFlags are shared by "events send" and "dev send".
type sendEventFlags struct {
	data     string
	dataFile string
	id       string
	ts       string
	version  string
}

func (f *sendEventFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&f.data, "data", "d", "", "Event data as a JSON object")
	cmd.Flags().StringVar(&f.dataFile, "data-file", "", `Read event data from a file ("-" for stdin)`)
	cmd.Flags().StringVar(&f.id, "id", "", "Event ID for idempotent delivery")
	cmd.Flags().StringVar(&f.ts, "ts", "", "Event time: Unix milliseconds or RFC3339 (default now)")
	cmd.Flags().StringVar(&f.version, "event-version", "", "Event schema version (the event's \"v\" field)")
}

func (f *sendEventFlags) send(cmd *cobra.Command, client *inngest.Client, name string) error {
	data, err := readObjectInput(f.data, f.dataFile)
	if err != nil {
		return err
	}
	ts, err := parseEventTS(f.ts)
	if err != nil {
		return err
	}
	ids, err := client.SendEvent(cmd.Context(), inngest.EventInput{
		Name: name, Data: data, ID: f.id, TS: ts, Version: f.version,
	})
	if err != nil {
		return fmt.Errorf("sending event: %w", err)
	}
	return output.Print(map[string]any{"name": name, "ids": ids}, outFormat())
}

func newEventsSendCmd() *cobra.Command {
	var f sendEventFlags

	cmd := &cobra.Command{
		Use:   "send <event-name>",
		Short: "Send an event",
		Long: `Send an event to Inngest Cloud (or the dev server with --dev).

Event data is a JSON object from --data or --data-file ("-" reads stdin). With an
event key configured the Event API is used; otherwise the event is sent through
the REST API with your signing/API key (intended for testing and debugging).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.version != "" && !state.DevMode && state.Config.GetEventKey() == "" {
				return clierr.Usagef("--event-version needs the Event API: configure an event key (INNGEST_EVENT_KEY)")
			}
			return f.send(cmd, newCloudClient(), args[0])
		},
	}

	f.register(cmd)
	return cmd
}

func newEventsSendBatchCmd() *cobra.Command {
	var file string

	cmd := &cobra.Command{
		Use:   "send-batch",
		Short: "Send many events in one request",
		Long: `Send a JSON array of events (up to 5 000 events / 3 MiB) through the Event API.

Each event is an object with at least a "name". Needs an event key (or --dev).
  inngest events send-batch --file events.json
  cat events.json | inngest events send-batch --file -`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := readInput("", file)
			if err != nil {
				return err
			}
			events, err := parseEventBatch(raw)
			if err != nil {
				return err
			}
			ids, err := newCloudClient().SendEvents(cmd.Context(), events)
			if err != nil {
				return fmt.Errorf("sending events: %w", err)
			}
			return output.Print(map[string]any{"count": len(events), "ids": ids}, outFormat())
		},
	}

	cmd.Flags().StringVar(&file, "file", "", `JSON array of events ("-" for stdin)`)
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

// parseEventBatch validates event names and the Event API batch limits.
func parseEventBatch(raw []byte) ([]json.RawMessage, error) {
	var events []json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, clierr.Usagef("--file must hold a JSON array of events: %v", err)
	}
	if len(events) == 0 || len(events) > inngest.MaxBatchEvents {
		return nil, clierr.Usagef("a batch must hold 1–%d events, got %d", inngest.MaxBatchEvents, len(events))
	}
	for i, e := range events {
		var probe struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(e, &probe); err != nil || probe.Name == "" {
			return nil, clierr.Usagef("event %d must be a JSON object with a \"name\"", i)
		}
	}
	body, err := json.Marshal(events)
	if err != nil {
		return nil, clierr.Usagef("cannot marshal events: %w", err)
	}
	if len(body) > inngest.MaxBatchBytes {
		return nil, clierr.Usagef("batch is %d bytes; the Event API accepts at most %d", len(body), inngest.MaxBatchBytes)
	}
	return events, nil
}

func newEventsGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <event-id>",
		Short: "Get an event, its payload and the runs it triggered",
		Long:  "Fetch an event by its ID (the internal ULID shown by events list) with its payload and the function runs it triggered.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newCloudClient()
			ctx := cmd.Context()

			event, err := client.GetEvent(ctx, args[0], true)
			if err != nil {
				return fmt.Errorf("getting event: %w", err)
			}
			runs, err := client.GetEventRuns(ctx, args[0])
			if err != nil {
				return fmt.Errorf("getting event runs: %w", err)
			}
			return output.Print(map[string]any{"event": event, "runs": runs}, outFormat())
		},
	}
}

type eventsListFlags struct {
	names   string
	limit   int
	since   string
	until   string
	cursor  string
	payload bool
	all     bool
}

func (f *eventsListFlags) options() (inngest.ListEventsOptions, error) {
	opts := inngest.ListEventsOptions{Names: splitCSV(f.names), IncludePayload: f.payload, Cursor: f.cursor}
	if len(opts.Names) > inngest.MaxEventNames {
		return opts, clierr.Usagef("--name takes at most %d event names", inngest.MaxEventNames)
	}
	maxLimit := inngest.MaxEventsPageSize
	if f.payload {
		maxLimit = inngest.MaxEventsPageSizeWithPayload
	}
	opts.Limit = f.limit
	if opts.Limit == 0 {
		opts.Limit = min(20, maxLimit)
	}
	if opts.Limit < 1 || opts.Limit > maxLimit {
		return opts, clierr.Usagef("--limit must be between 1 and %d%s", maxLimit, map[bool]string{true: " with --payload"}[f.payload])
	}
	var err error
	opts.From, opts.Until, err = timeRange(f.since, f.until)
	return opts, err
}

func newEventsListCmd() *cobra.Command {
	var f eventsListFlags

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List recent events",
		Long: `List received events, newest first. Without --since/--until the API returns
the last hour. Paginate with --after using page.cursor, or pass --all.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.options()
			if err != nil {
				return err
			}
			client := newCloudClient()
			events, page, err := client.ListEvents(cmd.Context(), opts)
			for pages := 1; err == nil && f.all && page.HasMore && page.Cursor != "" && pages < maxPages; pages++ {
				opts.Cursor = page.Cursor
				var more []inngest.Event
				more, page, err = client.ListEvents(cmd.Context(), opts)
				events = append(events, more...)
			}
			if err != nil {
				return fmt.Errorf("listing events: %w", err)
			}
			if f.all && page.HasMore {
				fmt.Fprintf(os.Stderr, "Warning: stopped after %d pages (%d events); continue with --after %s.\n", maxPages, len(events), page.Cursor)
			}
			return printList(events, page, eventRows(events))
		},
	}

	cmd.Flags().StringVar(&f.names, "name", "", "Exact event names (comma-separated, up to 20)")
	cmd.Flags().IntVar(&f.limit, "limit", 0, "Events per page: 1–50, or 1–5 with --payload (default 20, or 5 with --payload)")
	cmd.Flags().StringVar(&f.since, "since", "", "Start of time range: duration ago (1h) or RFC3339 (default: 1h before --until)")
	cmd.Flags().StringVar(&f.until, "until", "", "End of time range: duration ago or RFC3339 (default: now)")
	cmd.Flags().StringVar(&f.cursor, "after", "", "Pagination cursor (page.cursor from the previous response)")
	cmd.Flags().BoolVar(&f.payload, "payload", false, "Include each event's stored JSON (may contain personal data)")
	cmd.Flags().BoolVar(&f.all, "all", false, "Follow every page")

	return cmd
}

type eventRow struct {
	ID       string
	Name     string
	Received string
}

func eventRows(events []inngest.Event) []eventRow {
	rows := make([]eventRow, len(events))
	for i, e := range events {
		received := ""
		if e.ReceivedAt != nil {
			received = e.ReceivedAt.Local().Format("2006-01-02 15:04:05")
		}
		rows[i] = eventRow{ID: e.ID, Name: e.Name, Received: received}
	}
	return rows
}

func newEventsTypesCmd() *cobra.Command {
	var withSchema bool

	cmd := &cobra.Command{
		Use:   "types",
		Short: "List event types seen in this environment",
		Long: `List the event types Inngest has observed, optionally with the inferred JSON
schema of their data. On the dev server the names come from the last week of events.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			schemas, err := newCloudClient().ListEventSchemas(cmd.Context())
			if err != nil {
				return fmt.Errorf("listing event types: %w", err)
			}
			if withSchema {
				return printList(schemas, inngest.Page{}, nil)
			}
			names := make([]string, len(schemas))
			for i, s := range schemas {
				names[i] = s.Name
			}
			return printList(names, inngest.Page{}, nil)
		},
	}

	cmd.Flags().BoolVar(&withSchema, "schema", false, "Include the inferred data schema of each event type")
	return cmd
}
