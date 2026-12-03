package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
)

const (
	devInfoJSON      = `{"version":"1.50.0","startOpts":{"sdkURLs":["http://localhost:3000/api/inngest"]},"functions":[{"id":"fn-1"},{"id":"fn-2"}]}`
	devAppsJSON      = `{"data":[{"id":"my-app","name":"my-app"}],"page":{"hasMore":false}}`
	devFunctionsJSON = `{"data":[{"id":"fn-1","name":"My Fn","slug":"my-app-fn-1","triggers":[{"type":"EVENT","value":"user.signup"}]},
		{"id":"fn-2","name":"Paused Fn","slug":"my-app-fn-2","isPaused":true}],"page":{"hasMore":false}}`
	devRunsPage = `{"data":[{"id":"01RUN1","status":"COMPLETED","function":{"id":"fn-1","name":"My Fn","app":{"id":"my-app"}},
		"trigger":{"eventName":"user.signup"},"queuedAt":"2024-01-01T00:00:00Z","startedAt":"2024-01-01T00:00:01Z","endedAt":"2024-01-01T00:00:03Z"}],
		"page":{"cursor":"run-next","hasMore":true}}`
	devEventsPage = `{"data":[{"id":"01EVT1","name":"user.signup","receivedAt":"2024-06-15T12:00:00Z"}],"page":{"cursor":"ev-next","hasMore":true}}`
	devInvokeJSON = `{"data":{"runId":"01RUN1","queuedAt":"2024-01-01T00:00:00Z"}}`
	devInvokePath = "/api/v2/apps/my-app/functions/fn-1/invoke"
)

// devRequireNoAuth fails if any recorded request carried an Authorization header.
func devRequireNoAuth(t *testing.T, rec *recorder) {
	t.Helper()
	reqs := rec.all()
	if len(reqs) == 0 {
		t.Fatal("no requests were made")
	}
	for _, r := range reqs {
		if r.Auth != "" {
			t.Errorf("%s %s sent Authorization %q to the dev server", r.Method, r.Path, r.Auth)
		}
	}
}

// devRequestLines renders requests as "METHOD /path" for comparisons.
func devRequestLines(reqs []recordedRequest) string {
	lines := make([]string, len(reqs))
	for i, r := range reqs {
		lines[i] = r.Method + " " + r.Path
	}
	return strings.Join(lines, "\n")
}

// devClosedServerURL returns the URL of a server that is no longer listening.
func devClosedServerURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	return u
}

// devExecBrokenStdout runs cmd with os.Stdout pointing at a closed file, so
// every write to stdout fails.
func devExecBrokenStdout(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()

	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd.ExecuteContext(context.Background())
}

func TestDevCmdHasSubcommands(t *testing.T) {
	cmd := NewDevCmd()
	for _, name := range []string{"status", "functions", "runs", "send", "invoke", "events"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewDevCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestDevStatus_Online(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /dev": jsonOK(devInfoJSON)})
	// Cloud credentials are configured, but the dev group must never send them.
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "status")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	obj := decodeObject(t, got)
	if len(obj) != 4 || obj["status"] != "online" || obj["url"] != srv.URL || obj["version"] != "1.50.0" || obj["functions"] != float64(2) {
		t.Errorf("status = %v", obj)
	}
	if req := rec.last(t); req.Path != "/dev" {
		t.Errorf("path = %s", req.Path)
	}
	devRequireNoAuth(t, rec)

	state.Output = testOutputText
	got, err = runCmd(t, NewDevCmd(), "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"status: online", "version: 1.50.0", "functions: 2", "url: " + srv.URL} {
		if !strings.Contains(got, want) {
			t.Errorf("text missing %q:\n%s", want, got)
		}
	}
}

func TestDevStatus_Offline(t *testing.T) {
	setupDevState(t, devClosedServerURL(t))

	got, err := runCmd(t, NewDevCmd(), "status")
	requireExit(t, err, clierr.ExitCheckFailed)
	requireErrContains(t, err, "not reachable at "+state.DevServer)
	obj := decodeObject(t, got)
	msg, _ := obj["message"].(string)
	if obj["status"] != "offline" || obj["url"] != state.DevServer || !strings.Contains(msg, "npx inngest-cli@latest dev") {
		t.Errorf("offline status = %v", obj)
	}

	state.Output = testOutputTable
	got, err = runCmd(t, NewDevCmd(), "status")
	requireExit(t, err, clierr.ExitCheckFailed)
	if !strings.Contains(got, "status: offline") {
		t.Errorf("table offline status:\n%s", got)
	}
}

func TestDevStatus_PrintFailure(t *testing.T) {
	setupDevState(t, devClosedServerURL(t))

	err := devExecBrokenStdout(t, NewDevCmd(), "status")
	if !errors.Is(err, os.ErrClosed) {
		t.Errorf("err = %v, want the stdout write error", err)
	}
	if exitCode(err) == clierr.ExitCheckFailed {
		t.Errorf("a failed print must be reported instead of the offline check: %v", err)
	}
}

func TestDevStatus_NotADevServer(t *testing.T) {
	notFound, rec := newMockServer(t, map[string]http.HandlerFunc{"/dev": jsonStatus(http.StatusNotFound, v2NotFound)})
	setupDevState(t, notFound.URL)

	got, err := runCmd(t, NewDevCmd(), "status")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "fetching dev server info")
	requireErrContains(t, err, "status 404")
	if got != "" {
		t.Errorf("nothing should be printed, got %q", got)
	}
	devRequireNoAuth(t, rec)

	html, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/dev": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>hello</html>")) },
	})
	state.DevServer = html.URL
	_, err = runCmd(t, NewDevCmd(), "status")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "unmarshal dev info")
}

func TestDevFunctions(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/apps":                  jsonOK(devAppsJSON),
		"/api/v2/apps/my-app/functions": jsonOK(devFunctionsJSON),
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "functions")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || items[0]["id"] != "fn-1" || items[1]["isPaused"] != true || page["hasMore"] != false {
		t.Fatalf("items = %v page = %v", items, page)
	}
	if app, _ := items[0]["app"].(map[string]any); app["id"] != "my-app" {
		t.Errorf("function app = %v", items[0]["app"])
	}
	if lines := devRequestLines(rec.all()); lines != "GET /api/v2/apps\nGET /api/v2/apps/my-app/functions" {
		t.Errorf("requests:\n%s", lines)
	}
	devRequireNoAuth(t, rec)

	state.Output = testOutputTable
	got, err = runCmd(t, NewDevCmd(), "functions")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NAME", "ID", "TRIGGER", "APP", "STATUS", "My Fn", "EVENT:user.signup", "my-app", "active", "paused"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
}

func TestDevFunctions_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/api/v2/apps": jsonStatus(http.StatusBadRequest, v2BadRequest)})
	setupDevState(t, srv.URL)
	_, err := runCmd(t, NewDevCmd(), "functions")
	requireErrContains(t, err, "querying functions")
	requireErrContains(t, err, "bad request")

	// A dev server older than v1.50.0 has no /api/v2 routes at all.
	old, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/apps": func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
	})
	state.DevServer = old.URL
	_, err = runCmd(t, NewDevCmd(), "functions")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "v1.50.0")

	if _, err := runCmd(t, NewDevCmd(), "functions", "extra"); err == nil {
		t.Error("functions takes no arguments")
	}
}

func TestDevRuns(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/api/v2/runs": jsonOK(devRunsPage)})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "runs", "--limit", "5", "--since", "30m", "--status", "failed,completed",
		"--app", "my-app", "--function", "fn-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := rec.last(t)
	q := req.Query
	if req.Path != "/api/v2/runs" || fmt.Sprint(q["limit"]) != "[5]" || fmt.Sprint(q["status"]) != "[FAILED COMPLETED]" ||
		fmt.Sprint(q["appId"]) != "[my-app]" || fmt.Sprint(q["functionId"]) != "[fn-1]" || len(q["from"]) != 1 {
		t.Errorf("request %s query = %v", req.Path, q)
	}
	if from, err := time.Parse(time.RFC3339Nano, q["from"][0]); err != nil || time.Since(from) < 29*time.Minute || time.Since(from) > 31*time.Minute {
		t.Errorf("from = %v (%v), want about 30m ago", q["from"], err)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "01RUN1" || items[0]["functionId"] != "fn-1" || items[0]["appId"] != "my-app" ||
		items[0]["eventName"] != "user.signup" || page["cursor"] != "run-next" || page["hasMore"] != true {
		t.Errorf("items = %v page = %v", items, page)
	}

	if _, err := runCmd(t, NewDevCmd(), "runs"); err != nil {
		t.Fatal(err)
	}
	q = rec.last(t).Query
	if fmt.Sprint(q["limit"]) != "[20]" || len(q["status"])+len(q["appId"])+len(q["functionId"]) != 0 {
		t.Errorf("default query = %v", q)
	}
	if from, err := time.Parse(time.RFC3339Nano, q["from"][0]); err != nil || time.Since(from) < 59*time.Minute || time.Since(from) > 61*time.Minute {
		t.Errorf("default from = %v (%v), want about 1h ago", q["from"], err)
	}

	if _, err := runCmd(t, NewDevCmd(), "runs", "--since", "2024-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if from := rec.last(t).Query["from"]; fmt.Sprint(from) != "[2024-01-01T00:00:00Z]" {
		t.Errorf("RFC3339 --since from = %v", from)
	}
	devRequireNoAuth(t, rec)

	state.Output = testOutputTable
	got, stderr, err := runCmdStderr(t, NewDevCmd(), "runs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ID", "STATUS", "FUNCTION", "EVENT", "DURATION", "01RUN1", "COMPLETED", "My Fn", "user.signup", "2s"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "--after run-next") {
		t.Errorf("expected a next-page hint on stderr, got %q", stderr)
	}
}

func TestDevRuns_Validation(t *testing.T) {
	setupDevState(t, "http://127.0.0.1:1")
	for _, args := range [][]string{
		{"--limit", "0"},
		{"--limit", "101"},
		{"--since", "bogus"},
		{"--function", "fn-1"},
		{"--status", "DONE"},
	} {
		_, err := runCmd(t, NewDevCmd(), append([]string{"runs"}, args...)...)
		if exitCode(err) != clierr.ExitUsage {
			t.Errorf("%v: err = %v, want a usage error", args, err)
		}
	}
}

func TestDevRuns_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/api/v2/runs": jsonStatus(http.StatusBadRequest, v2BadRequest)})
	setupDevState(t, srv.URL)
	got, err := runCmd(t, NewDevCmd(), "runs")
	requireErrContains(t, err, "querying runs")
	if got != "" {
		t.Errorf("nothing should be printed, got %q", got)
	}
}

func TestDevSend(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /e/test": jsonOK(`{"ids":["dev-evt-1"],"status":200}`)})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "send", "app/test", "--data", `{"n":1}`, "--ts", "1700000000000",
		"--event-version", "v2", "--id", "dev-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	obj := decodeObject(t, got)
	if len(obj) != 2 || obj["name"] != "app/test" || fmt.Sprint(obj["ids"]) != "[dev-evt-1]" {
		t.Errorf("result = %v", obj)
	}
	req := rec.last(t)
	body := decodeBody(t, req.Body)
	data, _ := body["data"].(map[string]any)
	if req.Method != http.MethodPost || req.Path != "/e/test" || body["name"] != "app/test" || data["n"] != float64(1) ||
		body["ts"] != float64(1700000000000) || body["v"] != "v2" || body["id"] != "dev-id" {
		t.Errorf("request %s %s body = %v", req.Method, req.Path, body)
	}

	setStdin(t, `{"from":"stdin"}`)
	if _, err := runCmd(t, NewDevCmd(), "send", "app/test", "--data-file", "-"); err != nil {
		t.Fatal(err)
	}
	if data, _ := decodeBody(t, rec.last(t).Body)["data"].(map[string]any); data["from"] != "stdin" {
		t.Errorf("stdin data = %v", data)
	}
	devRequireNoAuth(t, rec)
}

func TestDevSend_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /e/test": jsonStatus(http.StatusBadRequest, `{"error":"invalid event","status":400}`),
	})
	setupDevState(t, srv.URL)

	_, err := runCmd(t, NewDevCmd(), "send", "x")
	requireErrContains(t, err, "sending event")
	requireErrContains(t, err, "invalid event")
	if n := len(rec.all()); n != 1 {
		t.Errorf("a 400 must not be retried, got %d requests", n)
	}

	for _, args := range [][]string{{"--data", "[1]"}, {"--data", "nope"}, {"--ts", "later"}} {
		_, err := runCmd(t, NewDevCmd(), append([]string{"send", "x"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if _, err := runCmd(t, NewDevCmd(), "send"); err == nil {
		t.Error("send without an event name must fail")
	}
	if n := len(rec.all()); n != 1 {
		t.Errorf("invalid input must not be sent, got %d requests", n)
	}
}

func TestDevInvoke(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/apps":                              jsonOK(devAppsJSON),
		"/api/v2/apps/my-app/functions":             jsonOK(devFunctionsJSON),
		"/api/v2/apps/my-app/functions/fn-1":        jsonOK(`{"data":{"id":"fn-1","name":"My Fn","slug":"my-app-fn-1"}}`),
		"/api/v2/apps/my-app/functions/my-app-fn-1": jsonOK(`{"data":{"id":"fn-1","name":"My Fn","slug":"my-app-fn-1"}}`),
		"POST " + devInvokePath:                     jsonOK(devInvokeJSON),
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "invoke", "my-app-fn-1", "--data", `{"x":1}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	obj := decodeObject(t, got)
	if obj["runId"] != "01RUN1" || obj["queuedAt"] == nil {
		t.Errorf("result = %v", obj)
	}
	if _, ok := obj["duplicate"]; ok {
		t.Errorf("a fresh invocation must not be marked duplicate: %v", obj)
	}
	want := "GET /api/v2/apps\nGET /api/v2/apps/my-app/functions\nPOST " + devInvokePath
	if lines := devRequestLines(rec.all()); lines != want {
		t.Errorf("requests:\n%s\nwant:\n%s", lines, want)
	}
	if body := rec.last(t).Body; body != `{"data":{"x":1}}` {
		t.Errorf("invoke body = %s", body)
	}

	// --app sends the slug verbatim; invoke uses the returned SDK ID.
	before := len(rec.all())
	got, err = runCmd(t, NewDevCmd(), "invoke", "my-app-fn-1", "--app", "my-app")
	if err != nil || decodeObject(t, got)["runId"] != "01RUN1" {
		t.Fatalf("--app invoke: %v %s", err, got)
	}
	want = "GET /api/v2/apps/my-app/functions/my-app-fn-1\nPOST " + devInvokePath
	if lines := devRequestLines(rec.all()[before:]); lines != want {
		t.Errorf("--app requests:\n%s\nwant:\n%s", lines, want)
	}
	if body := rec.last(t).Body; body != `{"data":{}}` {
		t.Errorf("no-data invoke body = %s", body)
	}

	file := t.TempDir() + "/payload.json"
	writeFile(t, file, `{"from":"file"}`)
	if _, err := runCmd(t, NewDevCmd(), "invoke", "fn-1", "--app", "my-app", "--data-file", file); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{"from":"file"}}` {
		t.Errorf("file invoke body = %s", body)
	}
	devRequireNoAuth(t, rec)
}

func TestDevInvoke_Duplicate(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/apps/my-app/functions/fn-1": jsonOK(`{"data":{"id":"fn-1"}}`),
		"POST " + devInvokePath: jsonStatus(http.StatusConflict,
			`{"data":{"runId":"01EARLIER"},"errors":[{"code":"duplicate_invocation","message":"already invoked"}]}`),
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "invoke", "fn-1", "--app", "my-app")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["runId"] != "01EARLIER" || obj["duplicate"] != true {
		t.Errorf("duplicate result = %v", obj)
	}
}

func TestDevInvoke_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/apps":                        jsonOK(devAppsJSON),
		"/api/v2/apps/my-app/functions":       jsonOK(devFunctionsJSON),
		"/api/v2/apps/my-app/functions/ghost": jsonStatus(http.StatusNotFound, v2NotFound),
		"POST " + devInvokePath:               jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"bad invoke"}]}`),
	})
	setupDevState(t, srv.URL)
	file := t.TempDir() + "/payload.json"
	writeFile(t, file, `{}`)

	for _, args := range [][]string{{"--data", "[1]"}, {"--data", `"x"`}, {"--data", "{}", "--data-file", file}} {
		_, err := runCmd(t, NewDevCmd(), append([]string{"invoke", "fn-1"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid data must be rejected before any request, got %d", n)
	}
	_, err := runCmd(t, NewDevCmd(), "invoke", "fn-1", "--data-file", t.TempDir()+"/missing.json")
	requireErrContains(t, err, "reading")

	_, err = runCmd(t, NewDevCmd(), "invoke", "no-such-fn")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "resolving function")
	_, err = runCmd(t, NewDevCmd(), "invoke", "ghost", "--app", "my-app")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "resolving function")

	got, err := runCmd(t, NewDevCmd(), "invoke", "fn-1")
	requireErrContains(t, err, "invoking function")
	requireErrContains(t, err, "bad invoke")
	if got != "" {
		t.Errorf("nothing should be printed, got %q", got)
	}
	if _, err := runCmd(t, NewDevCmd(), "invoke"); err == nil {
		t.Error("invoke without a function must fail")
	}
	devRequireNoAuth(t, rec)
}

func TestDevEvents(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/api/v2/events": jsonOK(devEventsPage)})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewDevCmd(), "events", "--name", "a,b", "--limit", "10", "--since", "30m", "--after", "c1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := rec.last(t)
	q := req.Query
	if req.Path != "/api/v2/events" || fmt.Sprint(q["name"]) != "[a b]" || fmt.Sprint(q["limit"]) != "[10]" ||
		fmt.Sprint(q["cursor"]) != "[c1]" || len(q["from"]) != 1 || len(q["until"]) != 0 || len(q["include"]) != 0 {
		t.Errorf("request %s query = %v", req.Path, q)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "01EVT1" || items[0]["receivedAt"] == nil || page["cursor"] != "ev-next" || page["hasMore"] != true {
		t.Errorf("items = %v page = %v", items, page)
	}

	for _, tc := range []struct {
		args           []string
		limit, include string
	}{
		{nil, "[20]", "[]"},
		{[]string{"--payload"}, "[5]", "[payload]"},
	} {
		if _, err := runCmd(t, NewDevCmd(), append([]string{"events"}, tc.args...)...); err != nil {
			t.Fatal(err)
		}
		if q := rec.last(t).Query; fmt.Sprint(q["limit"]) != tc.limit || fmt.Sprint(q["include"]) != tc.include {
			t.Errorf("%v: query = %v", tc.args, q)
		}
	}
	devRequireNoAuth(t, rec)

	state.Output = testOutputTable
	got, stderr, err := runCmdStderr(t, NewDevCmd(), "events")
	if err != nil {
		t.Fatal(err)
	}
	received := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	for _, want := range []string{"ID", "NAME", "RECEIVED", "01EVT1", "user.signup", received} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "--after ev-next") {
		t.Errorf("expected a next-page hint on stderr, got %q", stderr)
	}
}

func TestDevEvents_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/api/v2/events": jsonStatus(http.StatusBadRequest, v2BadRequest)})
	setupDevState(t, srv.URL)

	for _, args := range [][]string{{"--limit", "51"}, {"--payload", "--limit", "6"}, {"--since", "bogus"}} {
		_, err := runCmd(t, NewDevCmd(), append([]string{"events"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	_, err := runCmd(t, NewDevCmd(), "events")
	requireErrContains(t, err, "querying events")
	if _, err := runCmd(t, NewDevCmd(), "events", "--until", "1h"); err == nil {
		t.Error("dev events has no --until flag")
	}
}

func TestDevNewClient(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /dev": jsonOK(devInfoJSON)})
	setupCloudState(t, "https://api.example.invalid")
	state.DevServer = srv.URL
	state.AppVersion = "v9.9.9"

	client := newDevClient()
	if !client.IsDevMode() || client.HasEventKey() {
		t.Errorf("dev client: devMode=%v eventKey=%v", client.IsDevMode(), client.HasEventKey())
	}
	if info, err := client.GetDevInfo(context.Background()); err != nil || info.Version != "1.50.0" {
		t.Fatalf("GetDevInfo = %v, %v", info, err)
	}
	devRequireNoAuth(t, rec)
}
