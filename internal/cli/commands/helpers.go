package commands

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// newCloudClient builds a client from the resolved CLI state. The Event API
// host is INNGEST_EVENT_API_BASE_URL, then config event_api_base_url, then a
// custom --api-url (self-hosted), then https://inn.gs.
func newCloudClient() *inngest.Client {
	cfg := state.Config
	eventBase := cfg.GetEventAPIBaseURL()
	if eventBase == "" && state.APIBaseURL != config.DefaultAPIBaseURL {
		eventBase = state.APIBaseURL
	}
	return inngest.NewClient(inngest.ClientOptions{
		SigningKey:         cfg.GetAPICredential(),
		SigningKeyFallback: cfg.GetSigningKeyFallback(),
		V1SigningKey:       cfg.GetSigningKey(),
		EventKey:           cfg.GetEventKey(),
		EventAPIBaseURL:    eventBase,
		Env:                state.Env,
		APIBaseURL:         state.APIBaseURL,
		DevServerURL:       state.DevServer,
		DevMode:            state.DevMode,
		UserAgent:          "inngest-cli/" + state.AppVersion,
		Timeout:            state.Timeout,
	})
}

func requireCloud(what string) error {
	if state.DevMode {
		return clierr.Usagef("%s needs Inngest Cloud; run it without --dev", what)
	}
	return nil
}

// outFormat is the validated --output format.
func outFormat() output.Format { return output.Format(state.Output) }

// toPage converts an API page into the output envelope's page block.
func toPage(p inngest.Page) output.Page {
	return output.Page{Cursor: p.Cursor, HasMore: p.HasMore}
}

// printList prints items in the list envelope; rows (optional) is the table view.
func printList(items any, page inngest.Page, rows any) error {
	return output.PrintList(items, toPage(page), outFormat(), rows)
}

// splitCSV splits a comma-separated flag value, dropping empty items.
func splitCSV(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseSince turns a duration like "24h" (meaning that long ago) or an RFC3339
// timestamp into a time.
func parseSince(flag, value string) (time.Time, error) {
	if d, err := time.ParseDuration(value); err == nil {
		return time.Now().Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	return time.Time{}, clierr.Usagef("invalid --%s %q: use a duration ago (1h, 30m) or an RFC3339 timestamp", flag, value)
}

// timeRange parses --since/--until; an empty value leaves that bound unset.
// It rejects ranges whose start is not before their end.
func timeRange(since, until string) (time.Time, *time.Time, error) {
	var from time.Time
	if since != "" {
		t, err := parseSince("since", since)
		if err != nil {
			return time.Time{}, nil, err
		}
		from = t
	}
	if until == "" {
		return from, nil, nil
	}
	end, err := parseSince("until", until)
	if err != nil {
		return time.Time{}, nil, err
	}
	if !from.IsZero() && !from.Before(end) {
		return time.Time{}, nil, clierr.Usagef("--since must be before --until")
	}
	return from, &end, nil
}

// upperList upper-cases values and checks each is one of allowed.
func upperList(flag string, values, allowed []string) ([]string, error) {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strings.ToUpper(v)
		if !slices.Contains(allowed, out[i]) {
			return nil, clierr.Usagef("invalid --%s %q: use %s", flag, v, strings.Join(allowed, ", "))
		}
	}
	return out, nil
}

// requireAppForFunction enforces the API rule that function filters need an app.
func requireAppForFunction(function, app string) error {
	if function != "" && app == "" {
		return clierr.Usagef("--function needs --app: function IDs are only unique within an app")
	}
	return nil
}

// readInput returns raw bytes from --data, or from --data-file (a path, or "-"
// for stdin). Stdin is never read implicitly: that hangs agent harnesses.
func readInput(flagData, flagFile string) ([]byte, error) {
	switch {
	case flagData != "" && flagFile != "":
		return nil, clierr.Usagef("use either --data or --data-file, not both")
	case flagData != "":
		return []byte(flagData), nil
	case flagFile == "-":
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("reading stdin: %w", err)
		}
		return b, nil
	case flagFile != "":
		b, err := os.ReadFile(flagFile)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", flagFile, err)
		}
		return b, nil
	}
	return nil, nil
}

// readJSONInput parses JSON from --data or --data-file. Returns nil when
// nothing was provided.
func readJSONInput(flagData, flagFile string) (any, error) {
	raw, err := readInput(flagData, flagFile)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, clierr.Usagef("invalid JSON input: %v", err)
	}
	return v, nil
}

// readObjectInput is readJSONInput restricted to a JSON object; nothing
// provided yields an empty object.
func readObjectInput(flagData, flagFile string) (map[string]any, error) {
	raw, err := readInput(flagData, flagFile)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, clierr.Usagef("invalid JSON input: %v", err)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, clierr.Usagef("data must be a JSON object, e.g. '{\"key\": \"value\"}'")
	}
	return obj, nil
}

// addConfirmFlags registers --yes (alias --force) and --dry-run.
func addConfirmFlags(cmd *cobra.Command, yes, dryRun *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "Skip the confirmation prompt")
	cmd.Flags().BoolVar(yes, "force", false, "Alias for --yes")
	_ = cmd.Flags().MarkHidden("force")
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "Print what would happen without doing it")
}

// errAborted is returned when the user declines a confirmation prompt.
var errAborted = fmt.Errorf("aborted")

// confirm asks before a mutating action. Without --yes it prompts on a
// terminal and refuses (usage error) when there is no terminal to ask.
func confirm(yes bool, prompt string) error {
	if yes {
		return nil
	}
	if !isInteractive() {
		return clierr.Usagef("refusing to %s without confirmation: pass --yes", prompt)
	}
	fmt.Fprintf(os.Stderr, "%s? [y/N] ", upperFirst(prompt))
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	return errAborted
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// printDryRun reports the request a mutating command would have made.
func printDryRun(action string, request any) error {
	return output.Print(map[string]any{"dryRun": true, "action": action, "request": request}, outFormat())
}

// pollInterval is how often wait loops poll; a variable so tests run fast.
var pollInterval = 2 * time.Second
