package commands

import (
	"context"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	v2RunJSON = `{"id":"01RUN1","status":"COMPLETED","app":{"id":"app-1"},
		"function":{"id":"fn-1","name":"My Fn","slug":"app-1-fn-1","app":{"id":"app-1"}},
		"trigger":{"eventName":"user.signup","eventIds":["01EV"],"isBatch":true,"batchId":"b1","cronSchedule":"* * * * *"},
		"queuedAt":"2024-01-01T00:00:00Z","startedAt":"2024-01-01T00:00:01Z","endedAt":"2024-01-01T00:00:02Z",
		"durationMs":"1000","output":{"ok":true},"isDeferred":true,"deferredFrom":{"functionSlug":"parent"}}`
	v2RunsPage  = `{"data":[` + v2RunJSON + `],"page":{"cursor":"next-1","hasMore":true,"limit":20}}`
	v2TraceJSON = `{"data":{"runId":"01RUN1","rootSpan":{"id":"s1","name":"my-fn","status":"COMPLETED","stepOp":"RUN","durationMs":"12",
		"children":[{"id":"s2","name":"step-a","status":"COMPLETED","stepOp":"RUN","startedAt":"2024-01-01T00:00:01Z","endedAt":"2024-01-01T00:00:01.5Z"}]}}}`
)

// runJSON returns a v2 run body with the given status.
func runJSON(id, status string) string {
	return `{"data":{"id":"` + id + `","status":"` + status + `","function":{"id":"fn-1","name":"My Fn"}}}`
}

func TestRunsCmdHasSubcommands(t *testing.T) {
	cmd := NewRunsCmd()
	for _, name := range []string{"list", "get", "wait", "trace", "cancel", "replay", "watch", "jobs", "score"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewRunsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestRunsList_QueryAndEnvelope(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/runs": jsonOK(v2RunsPage)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "list", "--status", "failed,skipped", "--limit", "5", "--after", "c1",
		"--order", "asc", "--time-field", "startedAt", "--function", "fn-1", "--app", "app-1",
		"--since", "2h", "--until", "2099-06-01T00:00:00Z", "--output-data", "--query", `event.data.x == 1`, "--deferred", "false")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	q := rec.last(t).Query
	checks := map[string]string{
		"limit": "5", "cursor": "c1", "order": "ASC", "timeField": "startedAt", "functionId": "fn-1",
		"appId": "app-1", "query": `event.data.x == 1`, "isDeferred": "false",
	}
	for k, want := range checks {
		if len(q[k]) != 1 || q[k][0] != want {
			t.Errorf("query %s = %v, want %q", k, q[k], want)
		}
	}
	if strings.Join(q["status"], ",") != "FAILED,SKIPPED" || strings.Join(q["include"], ",") != "output,deferredFrom" {
		t.Errorf("status/include = %v / %v", q["status"], q["include"])
	}
	if len(q["from"]) != 1 || len(q["until"]) != 1 {
		t.Errorf("expected from/until, got %v", q)
	}

	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["functionId"] != "fn-1" || items[0]["appId"] != "app-1" || items[0]["batchId"] != "b1" {
		t.Errorf("items = %v", items)
	}
	if page["cursor"] != "next-1" || page["hasMore"] != true {
		t.Errorf("page = %v", page)
	}
}

func TestRunsList_Validation(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	for _, args := range []string{
		"--limit 0", "--limit 101", "--since bogus", "--until bogus", "--status DONE",
		"--function fn-1", "--order sideways", "--time-field createdAt", "--deferred maybe",
		"--since 1h --until 2h",
	} {
		_, err := runCmd(t, NewRunsCmd(), append([]string{"list"}, strings.Fields(args)...)...)
		if exitCode(err) != clierr.ExitUsage {
			t.Errorf("%s: err = %v, want a usage error", args, err)
		}
	}
}

func TestRunsList_DeferredTrueAndTable(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/runs": jsonOK(v2RunsPage)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, stderr, err := runCmdStderr(t, NewRunsCmd(), "list", "--deferred", "TRUE")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.last(t).Query["isDeferred"][0] != "true" {
		t.Errorf("isDeferred = %v", rec.last(t).Query["isDeferred"])
	}
	for _, want := range []string{"ID", "STATUS", "FUNCTION", "DURATION", "01RUN1", "My Fn", "1s"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "--after next-1") {
		t.Errorf("expected a next-page hint on stderr, got %q", stderr)
	}
}

func TestRunsList_All(t *testing.T) {
	var calls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				jsonOK(v2RunsPage)(w, r)
				return
			}
			if r.URL.Query().Get("cursor") != "next-1" {
				t.Errorf("second page cursor = %q", r.URL.Query().Get("cursor"))
			}
			jsonOK(`{"data":[`+v2RunJSON+`],"page":{"cursor":"unused","hasMore":false}}`)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || page["hasMore"] != false || page["cursor"] != nil || calls.Load() != 2 {
		t.Errorf("items=%d page=%v calls=%d", len(items), page, calls.Load())
	}
	for _, req := range rec.all() {
		if limit := strings.Join(req.Query["limit"], ","); limit != "100" {
			t.Errorf("limit = %q, want 100", limit)
		}
	}
}

func TestRunsList_AllHonorsExplicitLimit(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": jsonOK(`{"data":[],"page":{"hasMore":false}}`),
	})
	setupCloudState(t, srv.URL)

	if _, err := runCmd(t, NewRunsCmd(), "list", "--all", "--limit", "20"); err != nil {
		t.Fatal(err)
	}
	if limit := strings.Join(rec.last(t).Query["limit"], ","); limit != "20" {
		t.Errorf("limit = %q, want 20", limit)
	}
}

func TestRunsList_AllTruncates(t *testing.T) {
	var calls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == maxPages {
				jsonOK(`{"data":[`+v2RunJSON+`],"page":{"cursor":"resume-here","hasMore":true}}`)(w, r)
				return
			}
			jsonOK(v2RunsPage)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewRunsCmd(), "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != maxPages || page["hasMore"] != true || page["cursor"] != "resume-here" ||
		!strings.Contains(stderr, "continue with --after resume-here") {
		t.Errorf("items=%d page=%v stderr=%q", len(items), page, stderr)
	}
}

func TestRunsList_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/runs": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewRunsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	_, err = runCmd(t, NewRunsCmd(), "list", "--all")
	requireExit(t, err, clierr.ExitAuth)
}

func TestRunsGet_WithTrace(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/01RUN1":       jsonOK(`{"data":` + v2RunJSON + `}`),
		"/v2/runs/01RUN1/trace": jsonOK(v2TraceJSON),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "get", "01RUN1")
	if err != nil {
		t.Fatal(err)
	}
	run := decodeObject(t, got)
	if run["id"] != "01RUN1" || run["trace"] == nil || run["deferredFrom"] == nil {
		t.Errorf("run = %v", run)
	}
	for _, r := range rec.all() {
		if r.Query["include"][0] != "output" {
			t.Errorf("%s include = %v", r.Path, r.Query["include"])
		}
	}
}

func TestRunsGet_TextDetail(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/01RUN1":       jsonOK(`{"data":` + v2RunJSON + `}`),
		"/v2/runs/01RUN1/trace": jsonOK(v2TraceJSON),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, err := runCmd(t, NewRunsCmd(), "get", "01RUN1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Run ID:", "01RUN1", "My Fn (app-1-fn-1)", "Batch:", "b1", "Cron:", "Deferred by:", "parent",
		"Output:", `{"ok":true}`, "Trace:", "step-a [RUN]", "500ms", "12ms"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail missing %q:\n%s", want, got)
		}
	}

	output.SetFields([]string{"id"})
	got, err = runCmd(t, NewRunsCmd(), "get", "01RUN1", "--no-trace")
	if err != nil || strings.Contains(got, "Run ID:") || !strings.Contains(got, "id: 01RUN1") {
		t.Errorf("--fields should bypass the detail view: %q (%v)", got, err)
	}
}

func TestRunsGet_TraceStates(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/queued":       jsonOK(runJSON("queued", "QUEUED")),
		"/v2/runs/queued/trace": jsonStatus(http.StatusNotFound, v2NotFound),
		"/v2/runs/broken":       jsonOK(runJSON("broken", "RUNNING")),
		"/v2/runs/broken/trace": jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "get", "queued")
	if err != nil || decodeObject(t, got)["trace"] != nil {
		t.Fatalf("queued run: %v %s", err, got)
	}
	_, err = runCmd(t, NewRunsCmd(), "get", "broken")
	requireErrContains(t, err, "getting run trace")

	_, err = runCmd(t, NewRunsCmd(), "get", "missing")
	requireExit(t, err, clierr.ExitNotFound)
}

func TestRunsGet_Wait(t *testing.T) {
	var polls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/r1": func(w http.ResponseWriter, r *http.Request) {
			if polls.Add(1) < 3 {
				jsonOK(runJSON("r1", "RUNNING"))(w, r)
				return
			}
			jsonOK(runJSON("r1", "COMPLETED"))(w, r)
		},
		"/v2/runs/r2":       jsonOK(runJSON("r2", "FAILED")),
		"/v2/runs/r3":       jsonOK(runJSON("r3", "RUNNING")),
		"/v2/runs/r1/trace": jsonOK(v2TraceJSON),
		"/v2/runs/r2/trace": jsonOK(v2TraceJSON),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "get", "r1", "--wait")
	if err != nil || decodeObject(t, got)["status"] != "COMPLETED" || polls.Load() != 3 {
		t.Fatalf("wait: %v after %d polls: %s", err, polls.Load(), got)
	}

	got, err = runCmd(t, NewRunsCmd(), "get", "r2", "--wait")
	requireExit(t, err, clierr.ExitCheckFailed)
	if decodeObject(t, got)["status"] != "FAILED" {
		t.Errorf("the failed run must still be printed: %s", got)
	}

	_, err = runCmd(t, NewRunsCmd(), "get", "r3", "--wait", "--wait-timeout", "20ms")
	requireExit(t, err, clierr.ExitNetwork)
	requireErrContains(t, err, "timed out")
}

func TestWaitForRun_CancelledAndPollError(t *testing.T) {
	var polls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/r1": func(w http.ResponseWriter, r *http.Request) {
			if polls.Add(1) > 1 {
				jsonStatus(http.StatusNotFound, v2NotFound)(w, r)
				return
			}
			jsonOK(runJSON("r1", "RUNNING"))(w, r)
		},
	})
	setupCloudState(t, srv.URL)
	client := newCloudClient()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := waitForRun(ctx, client, &inngest.FunctionRun{ID: "r1", Status: "RUNNING"}, time.Minute)
	requireExit(t, err, clierr.ExitInterrupted)

	_, err = waitForRun(context.Background(), client, &inngest.FunctionRun{ID: "r1", Status: "RUNNING"}, time.Minute)
	requireErrContains(t, err, "waiting for run")
}

func TestRunsWait(t *testing.T) {
	var slowPolls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/ok":  jsonOK(runJSON("ok", "COMPLETED")),
		"/v2/runs/bad": jsonOK(runJSON("bad", "CANCELLED")),
		"/v2/runs/slow": func(w http.ResponseWriter, r *http.Request) {
			status := "QUEUED"
			if slowPolls.Add(1) > 1 {
				status = "RUNNING"
			}
			jsonOK(runJSON("slow", status))(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "wait", "ok")
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := decodeList(t, got); len(items) != 1 {
		t.Errorf("items = %v", items)
	}

	got, err = runCmd(t, NewRunsCmd(), "wait", "ok", "bad")
	requireExit(t, err, clierr.ExitCheckFailed)
	requireErrContains(t, err, "bad (CANCELLED)")
	if items, _ := decodeList(t, got); len(items) != 2 {
		t.Errorf("items = %v", items)
	}

	_, err = runCmd(t, NewRunsCmd(), "wait", "missing")
	requireExit(t, err, clierr.ExitNotFound)
	got, err = runCmd(t, NewRunsCmd(), "wait", "ok", "slow", "--wait-timeout", "150ms")
	requireExit(t, err, clierr.ExitNetwork)
	requireErrContains(t, err, "waiting for run slow (last status RUNNING)")
	items, _ := decodeList(t, got)
	if len(items) != 2 || items[0]["id"] != "ok" || items[0]["status"] != "COMPLETED" ||
		items[1]["id"] != "slow" || items[1]["status"] != "RUNNING" {
		t.Errorf("want completed and timed-out runs in order, got %v", items)
	}
	_, err = runCmd(t, NewRunsCmd(), "wait")
	if err == nil {
		t.Error("wait without IDs must fail")
	}
}

func TestRunsTrace(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/01RUN1/trace": jsonOK(v2TraceJSON),
		"/v2/runs/empty/trace":  jsonOK(`{"data":{"runId":"empty"}}`),
		"/v2/runs/bad/trace":    jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "trace", "01RUN1")
	if err != nil || decodeObject(t, got)["id"] != "s1" {
		t.Fatalf("json trace: %v %s", err, got)
	}
	state.Output = testOutputText
	got, err = runCmd(t, NewRunsCmd(), "trace", "01RUN1")
	if err != nil || !strings.Contains(got, "my-fn [RUN]") || !strings.Contains(got, "  step-a [RUN]") {
		t.Fatalf("text trace: %v\n%s", err, got)
	}

	_, err = runCmd(t, NewRunsCmd(), "trace", "empty")
	requireExit(t, err, clierr.ExitNotFound)
	_, err = runCmd(t, NewRunsCmd(), "trace", "bad")
	requireErrContains(t, err, "getting run trace")
}

func TestRunsCancel(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/runs/r1/cancel":   jsonOK(`{"data":{"runId":"r1"}}`),
		"POST /v2/runs/done/cancel": jsonStatus(http.StatusConflict, `{"errors":[{"code":"run_already_ended","message":"run has already ended"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "cancel", "r1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["runId"] != "r1" || obj["status"] != "CANCELLED" {
		t.Errorf("result = %v", obj)
	}
	if rec.last(t).Body != "{}" {
		t.Errorf("cancel body = %q, want {}", rec.last(t).Body)
	}

	if _, err := runCmd(t, NewRunsCmd(), "cancel", "r1", "--force"); err != nil {
		t.Errorf("--force alias: %v", err)
	}

	_, err = runCmd(t, NewRunsCmd(), "cancel", "done", "-y")
	requireExit(t, err, clierr.ExitConflict)
}

func TestRunsCancel_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/runs/r1/cancel": jsonOK(`{"data":{"runId":"r1"}}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "cancel", "r1", "--dry-run")
	if err != nil || decodeObject(t, got)["dryRun"] != true || len(rec.all()) != 0 {
		t.Fatalf("dry run: %v %s (requests %d)", err, got, len(rec.all()))
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewRunsCmd(), "cancel", "r1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--yes")

	setInteractive(t, true)
	setStdin(t, "n\n")
	_, stderr, err := runCmdStderr(t, NewRunsCmd(), "cancel", "r1")
	requireErrContains(t, err, "aborted")
	if !strings.Contains(stderr, "Cancel run r1? [y/N]") {
		t.Errorf("prompt = %q", stderr)
	}
	if len(rec.all()) != 0 {
		t.Error("declining must not cancel")
	}

	setStdin(t, "yes\n")
	if _, _, err := runCmdStderr(t, NewRunsCmd(), "cancel", "r1"); err != nil || len(rec.all()) != 1 {
		t.Fatalf("confirmed cancel: %v", err)
	}
}

func TestRunsReplay(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/runs/r1/rerun":  jsonOK(`{"data":{"runId":"r2"}}`),
		"POST /v2/runs/bad/rerun": jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"rerun step not found"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "replay", "r1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["originalRunId"] != "r1" || obj["runId"] != "r2" {
		t.Errorf("result = %v", obj)
	}
	if rec.last(t).Body != "{}" {
		t.Errorf("body = %q", rec.last(t).Body)
	}

	if _, err := runCmd(t, NewRunsCmd(), "rerun", "r1", "--yes", "--from-step", "s1", "--input", `[{"a":1}]`); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"fromStep":{"stepId":"s1","input":[{"a":1}]}}` {
		t.Errorf("from-step body = %s", body)
	}

	for _, args := range [][]string{{"--input", "[1]"}, {"--from-step", "s1", "--input", `{"a":1}`}} {
		_, err := runCmd(t, NewRunsCmd(), append([]string{"replay", "r1", "--yes"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	_, err = runCmd(t, NewRunsCmd(), "replay", "bad", "--yes", "--from-step", "nope")
	requireErrContains(t, err, "rerun step not found")
}

func TestRunsReplay_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	setInteractive(t, false)

	_, err := runCmd(t, NewRunsCmd(), "replay", "r1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "refusing to replay run r1 without confirmation: pass --yes")

	got, err := runCmd(t, NewRunsCmd(), "replay", "r1", "--from-step", "s1", "--input", `["replacement"]`, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	want := decodeObject(t, `{"dryRun":true,"action":"replay run",
		"request":{"runId":"r1","fromStep":{"stepId":"s1","input":["replacement"]}}}`)
	if obj := decodeObject(t, got); !reflect.DeepEqual(obj, want) {
		t.Errorf("dry run = %v, want %v", obj, want)
	}
	if reqs := rec.all(); len(reqs) != 0 {
		t.Errorf("refusals and dry runs must not call the API: %+v", reqs)
	}
}

func TestRunsWatch_NDJSONAndStatusChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			switch {
			case n == 2:
				jsonStatus(http.StatusRequestTimeout, `{"errors":[{"message":"request timed out"}]}`)(w, r)
			case n <= 3:
				jsonOK(`{"data":[{"id":"r1","status":"RUNNING"}],"page":{}}`)(w, r)
			case n <= 6:
				jsonOK(`{"data":[{"id":"r1","status":"COMPLETED"},{"id":"r2","status":"QUEUED"}],"page":{}}`)(w, r)
			default:
				cancel()
			}
		},
	})
	setupCloudState(t, srv.URL)

	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			if err := watchRuns(ctx, newCloudClient(), inngest.ListRunsOptions{AppIDs: []string{"app-1"}}, time.Millisecond); err != nil {
				t.Errorf("watch: %v", err)
			}
		})
	})

	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"RUNNING"`) || !strings.Contains(lines[1], `"COMPLETED"`) || !strings.Contains(lines[2], `"r2"`) {
		t.Errorf("NDJSON lines = %q", lines)
	}
	if !strings.Contains(stderr, "Error polling runs") {
		t.Errorf("stderr = %q", stderr)
	}
	reqs := rec.all()
	if len(reqs) != 7 {
		t.Fatalf("requests = %d, want 7", len(reqs))
	}
	from := strings.Join(reqs[0].Query["from"], ",")
	fields := [...]string{"queuedAt", "startedAt", "endedAt"}
	for i, r := range reqs[:6] {
		if got, want := strings.Join(r.Query["timeField"], ","), fields[i%len(fields)]; got != want {
			t.Errorf("request %d timeField = %q, want %q", i, got, want)
		}
		if got := strings.Join(r.Query["appId"], ","); got != "app-1" {
			t.Errorf("request %d appId = %q, want app-1", i, got)
		}
		if got := strings.Join(r.Query["from"], ","); got == "" || got != from {
			t.Errorf("request %d from = %q, want the original window start %q after a failed poll", i, got, from)
		}
	}
	if got := strings.Join(reqs[6].Query["from"], ","); got == "" || got == from {
		t.Errorf("from = %q, want it to advance after a successful poll", got)
	}
}

func TestRunsWatch_FollowsPages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			switch calls.Add(1) {
			case 1:
				jsonOK(`{"data":[{"id":"r1","status":"QUEUED"}],"page":{"hasMore":true,"cursor":"next"}}`)(w, r)
			case 2:
				jsonOK(`{"data":[{"id":"r2","status":"QUEUED"}],"page":{"cursor":"last"}}`)(w, r)
			case 3, 4:
				jsonOK(`{"data":[],"page":{}}`)(w, r)
			default:
				cancel()
			}
		},
	})
	setupCloudState(t, srv.URL)

	var err error
	out := captureStdout(t, func() {
		_ = captureStderr(t, func() {
			err = watchRuns(ctx, newCloudClient(), inngest.ListRunsOptions{}, time.Millisecond)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || decodeObject(t, lines[0])["id"] != "r1" || decodeObject(t, lines[1])["id"] != "r2" {
		t.Errorf("NDJSON lines = %q, want both pages", lines)
	}
	reqs := rec.all()
	if len(reqs) != 5 {
		t.Fatalf("requests = %d, want 5", len(reqs))
	}
	for i, want := range []struct{ field, cursor string }{
		{"queuedAt", ""}, {"queuedAt", "next"}, {"startedAt", ""}, {"endedAt", ""}, {"queuedAt", ""},
	} {
		q := reqs[i].Query
		if strings.Join(q["timeField"], ",") != want.field || strings.Join(q["cursor"], ",") != want.cursor {
			t.Errorf("request %d timeField/cursor = %v/%v, want %q/%q", i, q["timeField"], q["cursor"], want.field, want.cursor)
		}
	}
}

func TestRunsWatch_StopsOnPermanentAPIError(t *testing.T) {
	for _, tt := range []struct {
		status int
		exit   int
	}{
		{http.StatusBadRequest, clierr.ExitError},
		{http.StatusNotFound, clierr.ExitNotFound},
		{http.StatusUnprocessableEntity, clierr.ExitError},
		{http.StatusNotImplemented, clierr.ExitError},
	} {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var calls atomic.Int32
			srv, _ := newMockServer(t, map[string]http.HandlerFunc{
				"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) > 1 {
						cancel()
					}
					jsonStatus(tt.status, v2BadRequest)(w, r)
				},
			})
			setupCloudState(t, srv.URL)

			var err error
			_ = captureStderr(t, func() {
				err = watchRuns(ctx, newCloudClient(), inngest.ListRunsOptions{}, time.Millisecond)
			})
			requireExit(t, err, tt.exit)
			if got := clierr.HTTPStatus(err); got != tt.status {
				t.Errorf("HTTP status = %d, want %d", got, tt.status)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("requests = %d, want 1", got)
			}
		})
	}
}

func TestRunsWatch_TextStopsOnAuthError(t *testing.T) {
	var calls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) > 1 {
				jsonStatus(http.StatusUnauthorized, v2Unauthorized)(w, r)
				return
			}
			jsonOK(`{"data":[`+v2RunJSON+`],"page":{}}`)(w, r)
		},
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	var err error
	out := captureStdout(t, func() {
		_ = captureStderr(t, func() {
			err = watchRuns(context.Background(), newCloudClient(), inngest.ListRunsOptions{}, time.Millisecond)
		})
	})
	requireExit(t, err, clierr.ExitAuth)
	if !strings.Contains(out, "COMPLETED") || !strings.Contains(out, "My Fn") {
		t.Errorf("text line = %q", out)
	}
}

func TestRunsWatch_Validation(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	_, err := runCmd(t, NewRunsCmd(), "watch", "--interval", "100ms")
	requireExit(t, err, clierr.ExitUsage)
	_, err = runCmd(t, NewRunsCmd(), "watch", "--function", "f")
	requireExit(t, err, clierr.ExitUsage)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := NewRunsCmd()
	cmd.SetArgs([]string{"watch", "--interval", "1s"})
	_ = captureStderr(t, func() {
		if err := cmd.ExecuteContext(ctx); err != nil {
			t.Errorf("a cancelled watch should exit cleanly: %v", err)
		}
	})
}

func TestRunsWatch_CancelDuringPoll(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs": func(w http.ResponseWriter, r *http.Request) {
			cancel()
			jsonStatus(http.StatusBadRequest, v2BadRequest)(w, r)
		},
	})
	setupCloudState(t, srv.URL)
	_ = captureStderr(t, func() {
		if err := watchRuns(ctx, newCloudClient(), inngest.ListRunsOptions{}, time.Millisecond); err != nil {
			t.Errorf("watch: %v", err)
		}
	})
}

func TestRunsJobs(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v1/runs/r1/jobs": jsonOK(`{"data":[{"JobID":"j1","kind":"edge","at":"2024-01-01T00:00:00Z","position":2,"attempt":1,"Raw":{"x":1}}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "jobs", "r1")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "j1" || items[0]["kind"] != "edge" {
		t.Errorf("jobs = %v", items)
	}
	if rec.last(t).Auth == "" {
		t.Error("v1 request must carry the signing key")
	}

	state.Config = &config.Config{APIKey: "api-key-only"}
	_, err = runCmd(t, NewRunsCmd(), "jobs", "r1")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "signing key")
}

func TestRunsScore(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/runs/r1/scores": jsonOK(`{"data":[{"runId":"r1","name":"accuracy","value":0.9}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "score", "r1", "--name", "accuracy", "--value", "0.9", "--experiment", "exp", "--variant", "a")
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := decodeList(t, got); len(items) != 1 || items[0]["name"] != "accuracy" {
		t.Errorf("scores = %v", items)
	}
	if body := rec.last(t).Body; body != `[{"name":"accuracy","value":0.9,"experiment":{"id":"exp","variant":"a"}}]` {
		t.Errorf("body = %s", body)
	}

	for _, value := range []string{"true", "false", "-1.5e2"} {
		if _, err := runCmd(t, NewRunsCmd(), "score", "r1", "--name", "n", "--value", value, "--step", "grade"); err != nil {
			t.Fatal(err)
		}
		if body := rec.last(t).Body; body != `[{"name":"n","value":`+value+`,"stepId":"grade"}]` {
			t.Errorf("--value %s body = %s", value, body)
		}
	}

	file := t.TempDir() + "/scores.json"
	batch := `[{"name":"a","value":1},{"name":"b","value":false,"stepId":"s"}]`
	writeFile(t, file, batch)
	if _, err := runCmd(t, NewRunsCmd(), "score", "r1", "--file", file); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != batch {
		t.Errorf("file body = %s", body)
	}
}

func TestRunsScore_Validation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	t.Cleanup(func() {
		if n := len(rec.all()); n != 0 {
			t.Errorf("made %d requests for invalid score input, want none", n)
		}
	})
	dir := t.TempDir()
	valid := dir + "/valid.json"
	writeFile(t, valid, `[{"name":"a","value":1}]`)
	bad := dir + "/bad.json"
	writeFile(t, bad, `{"name":"a"}`)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing value", []string{"--name", "n"}, "pass --name and --value"},
		{"missing name", []string{"--value", "1"}, "pass --name and --value"},
		{"missing variant", []string{"--name", "n", "--value", "1", "--experiment", "e"}, "--experiment and --variant go together"},
		{"step and experiment", []string{"--name", "n", "--value", "1", "--step", "s", "--experiment", "e", "--variant", "v"}, "experiment scores must be run-scoped"},
		{"file is not an array", []string{"--file", bad}, "--file must hold a JSON array"},
		{"file and name", []string{"--file", valid, "--name", "n"}, "not both"},
		{"file and step", []string{"--file", valid, "--step", "s"}, "--file cannot be combined"},
		{"file and empty step", []string{"--file", valid, "--step="}, "--file cannot be combined"},
		{"file and experiment", []string{"--file", valid, "--experiment", "e"}, "--file cannot be combined"},
		{"file and variant", []string{"--file", valid, "--variant", "v"}, "--file cannot be combined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCmd(t, NewRunsCmd(), append([]string{"score", "r1"}, tc.args...)...)
			requireExit(t, err, clierr.ExitUsage)
			requireErrContains(t, err, tc.want)
		})
	}

	_, err := runCmd(t, NewRunsCmd(), "score", "r1", "--file", dir+"/missing.json")
	requireErrContains(t, err, "reading")

	for _, value := range []string{"", "good", `"quoted"`, `"true"`, "[1]", "{}", "null", "NaN", "Inf", "1e309"} {
		_, err := runCmd(t, NewRunsCmd(), "score", "r1", "--name", "n", "--value", value)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "--value must be a number or true/false")
	}

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"empty file", "", "--file must hold a JSON array"},
		{"empty batch", `[]`, "1–100 scores, got 0"},
		{"oversized batch", `[` + strings.Repeat(`{"name":"n","value":1},`, inngest.MaxScoresPerRequest) + `{"name":"n","value":1}]`, "1–100 scores, got 101"},
		{"text", `[{"name":"a","value":1},{"name":"b","value":"good"}]`, "score 2: value must be a number or true/false"},
		{"overflow", `[{"name":"a","value":1e309}]`, "score 1: value must be a number or true/false"},
		{"missing value", `[{"name":"a"}]`, "score 1: value must be a number or true/false"},
		{"null value", `[{"name":"a","value":null}]`, "score 1: value must be a number or true/false"},
		{"step and experiment", `[{"name":"a","value":1,"stepId":"s","experiment":{"id":"e","variant":"v"}}]`, "experiment scores must be run-scoped"},
	} {
		t.Run("file/"+tc.name, func(t *testing.T) {
			file := t.TempDir() + "/scores.json"
			writeFile(t, file, tc.body)
			_, err := runCmd(t, NewRunsCmd(), "score", "r1", "--file", file)
			requireExit(t, err, clierr.ExitUsage)
			requireErrContains(t, err, tc.want)
		})
	}
}

func TestRunHelpers(t *testing.T) {
	started := time.Now().Add(-3 * time.Second)
	if d := runDuration(inngest.FunctionRun{StartedAt: &started}); !strings.HasSuffix(d, "…") {
		t.Errorf("running duration = %q", d)
	}
	if d := runDuration(inngest.FunctionRun{}); d != "" {
		t.Errorf("empty duration = %q", d)
	}
	if l := runStartedLabel(inngest.FunctionRun{QueuedAt: &started}); l == "" {
		t.Error("queued label should fall back to queuedAt")
	}
	if l := runStartedLabel(inngest.FunctionRun{}); l != "" {
		t.Errorf("empty label = %q", l)
	}
	if n := runFunctionName(inngest.FunctionRun{FunctionID: "f"}); n != "f" {
		t.Errorf("name fallback = %q", n)
	}
	if s := formatJSONInline([]byte(`"plain"`)); s != "plain" {
		t.Errorf("formatJSONInline = %q", s)
	}
	if s := formatLocalTime(nil); s != "" {
		t.Errorf("formatLocalTime(nil) = %q", s)
	}
}

func TestRunsGet_TimeoutDuringPoll(t *testing.T) {
	var calls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/slow": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) > 1 {
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
			}
			jsonOK(runJSON("slow", "RUNNING"))(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewRunsCmd(), "get", "slow", "--wait", "--wait-timeout", "50ms")
	requireExit(t, err, clierr.ExitNetwork)
	requireErrContains(t, err, "timed out after 50ms")
}

func TestRuns_OutputWriteFailures(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/runs/ok":       jsonOK(runJSON("ok", "COMPLETED")),
		"/v2/runs/ok/trace": jsonOK(v2TraceJSON),
	})
	setupCloudState(t, srv.URL)
	if err := runCmdClosedStdout(t, NewRunsCmd(), "get", "ok"); err == nil || exitCode(err) == clierr.ExitCheckFailed {
		t.Errorf("get: err = %v, want the write error", err)
	}
	if err := runCmdClosedStdout(t, NewRunsCmd(), "wait", "ok"); err == nil {
		t.Error("wait: want the write error")
	}
}

func TestWatchRuns_ForgetOldStatuses(t *testing.T) {
	setupCloudState(t, "")
	now := time.Now()
	printed := watchedRuns{
		"expired": {status: statusRunning, lastSeen: now.Add(-2 * watchOverlap)},
		"recent":  {status: statusRunning, lastSeen: now.Add(-2 * watchOverlap)},
	}
	stdout := captureStdout(t, func() {
		if err := printRunChanges([]inngest.FunctionRun{{ID: "recent", Status: statusRunning}}, printed, now); err != nil {
			t.Error(err)
		}
	})
	if stdout != "" {
		t.Errorf("duplicate status printed: %s", stdout)
	}
	printed.forgetBefore(now.Add(-watchOverlap))
	if _, ok := printed["expired"]; ok {
		t.Error("run last seen outside the overlap was retained")
	}
	if got := printed["recent"]; !got.lastSeen.Equal(now) || got.status != statusRunning {
		t.Errorf("recent run not retained: %v", got)
	}
}

func TestPrintRunChanges_WriteFailure(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	_ = w.Close()
	old := os.Stdout
	os.Stdout = w
	err = printRunChanges([]inngest.FunctionRun{{ID: "r1", Status: "RUNNING"}}, watchedRuns{}, time.Now())
	os.Stdout = old
	if err == nil {
		t.Fatal("want the write error")
	}
}

func TestRunsWatch_StopsOnWriteFailure(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/runs": jsonOK(`{"data":[{"id":"r1","status":"RUNNING"}],"page":{}}`)})
	setupCloudState(t, srv.URL)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	_ = w.Close()
	old := os.Stdout
	os.Stdout = w
	_ = captureStderr(t, func() {
		err = watchRuns(context.Background(), newCloudClient(), inngest.ListRunsOptions{}, time.Millisecond)
	})
	os.Stdout = old
	if err == nil {
		t.Fatal("want the write error")
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "b", "c"); got != "b" {
		t.Errorf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Errorf("all empty = %q", got)
	}
}

// Regression: the dev server reports a sleeping run as COMPLETED with no
// endedAt; "runs wait" must keep polling until the run really ends.
func TestRunsWait_DevKeepsPollingUnendedRun(t *testing.T) {
	var calls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /api/v2/runs/sleepy": func(w http.ResponseWriter, r *http.Request) {
			body := `{"data":{"id":"sleepy","status":"COMPLETED","startedAt":"2026-09-01T10:00:00Z"}}`
			if calls.Add(1) >= 3 {
				body = `{"data":{"id":"sleepy","status":"COMPLETED","startedAt":"2026-09-01T10:00:00Z","endedAt":"2026-09-01T10:05:00Z"}}`
			}
			jsonOK(body)(w, r)
		},
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewRunsCmd(), "wait", "sleepy")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 1 || items[0]["status"] != "COMPLETED" || items[0]["endedAt"] == nil || calls.Load() != 3 {
		t.Errorf("items = %v after %d polls, want the ended run after 3", items, calls.Load())
	}
}
