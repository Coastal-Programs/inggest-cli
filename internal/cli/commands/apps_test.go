package commands

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
)

const (
	appsSyncedAt = "2024-03-04T05:06:07Z"
	appsApp1JSON = `{"id":"app-1","name":"Shop","method":"SERVE","functionCount":3,
		"latestSync":{"status":"success","syncedAt":"` + appsSyncedAt + `","sdkLanguage":"typescript","sdkVersion":"3.0.0"}}`
	appsApp2JSON = `{"id":"app-2","name":"Billing","method":"CONNECT","functionCount":1,"latestSync":{"sdkLanguage":"go"}}`
	appsApp3JSON = `{"id":"app-3","name":"Bare","method":"API"}`
	appsSyncJSON = `{"id":"sync-1","appId":"app-1","status":"success","url":"https://example.com/api/inngest","sdkLanguage":"go"}`
)

// appsRunClosedStdout runs cmd with os.Stdout pointing at a closed file so
// every write to stdout fails.
func appsRunClosedStdout(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating pipe: %v", err)
	}
	_ = r.Close()
	_ = w.Close()
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(context.Background())
	return cmd.Execute()
}

func TestAppsCmdHasSubcommands(t *testing.T) {
	cmd := NewAppsCmd()
	for _, name := range []string{"list", "get", "sync", "syncs"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewAppsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestAppsList_PaginatesAndJSON(t *testing.T) {
	var calls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				jsonOK(`{"data":[`+appsApp1JSON+`],"page":{"cursor":"c2","hasMore":true}}`)(w, r)
				return
			}
			jsonOK(`{"data":[`+appsApp2JSON+`],"page":{"hasMore":false}}`)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "list")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || items[0]["id"] != "app-1" || items[1]["id"] != "app-2" || page["hasMore"] != false {
		t.Errorf("items = %v page = %v", items, page)
	}
	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if q := url.Values(reqs[0].Query); q.Get("limit") != "100" || q.Has("archived") || q.Has("cursor") {
		t.Errorf("first query = %v", q)
	}
	if q := url.Values(reqs[1].Query); q.Get("cursor") != "c2" || q.Get("limit") != "100" {
		t.Errorf("second query = %v", q)
	}
	if reqs[0].Auth == "" {
		t.Error("request must carry a credential")
	}
}

func TestAppsList_Archived(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/apps": jsonOK(`{"data":[],"page":{"hasMore":false}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "list", "--archived")
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := decodeList(t, got); len(items) != 0 {
		t.Errorf("items = %v", items)
	}
	if q := url.Values(rec.last(t).Query); q.Get("archived") != "true" || q.Get("limit") != "100" {
		t.Errorf("query = %v", q)
	}
}

func TestAppsList_Table(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/apps": jsonOK(`{"data":[` + appsApp1JSON + `,` + appsApp2JSON + `,` + appsApp3JSON + `]}`),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, err := runCmd(t, NewAppsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	synced, _ := time.Parse(time.RFC3339, appsSyncedAt)
	for _, want := range []string{"NAME", "ID", "METHOD", "FUNCTIONS", "SDK", "SYNCED",
		"Shop", "app-1", "SERVE", "typescript/3.0.0", synced.Local().Format("2006-01-02 15:04"),
		"Billing", "CONNECT", "Bare", "API"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected header + 3 rows, got:\n%s", got)
	}
	if fields := strings.Fields(lines[2]); fields[len(fields)-1] != "go" {
		t.Errorf("SDK without a version should be just the language: %q", lines[2])
	}
	if strings.Contains(got, "go/") {
		t.Errorf("no trailing slash expected for a versionless SDK:\n%s", got)
	}
}

func TestAppsList_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/apps": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewAppsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing apps")

	_, err = runCmd(t, NewAppsCmd(), "list", "extra")
	if err == nil {
		t.Error("list takes no arguments")
	}
}

func TestAppsGet(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1": jsonOK(`{"data":` + appsApp1JSON + `}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "get", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	app := decodeObject(t, got)
	sync, _ := app["latestSync"].(map[string]any)
	if app["id"] != "app-1" || app["name"] != "Shop" || app["functionCount"] != float64(3) || sync["sdkVersion"] != "3.0.0" {
		t.Errorf("app = %v", app)
	}
	if rec.last(t).Path != "/v2/apps/app-1" {
		t.Errorf("path = %s", rec.last(t).Path)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewAppsCmd(), "get", "app-1")
	if err != nil || !strings.Contains(got, "name: Shop") {
		t.Errorf("text output: %v\n%s", err, got)
	}

	_, err = runCmd(t, NewAppsCmd(), "get", "missing")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting app")

	_, err = runCmd(t, NewAppsCmd(), "get")
	if err == nil {
		t.Error("get needs exactly one argument")
	}
}

func TestAppsSync_Success(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/syncs": jsonOK(`{"data":{"id":"sync-9","appId":"app-1","status":"success"}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "sync", "app-1", "--url", "https://example.com/api/inngest")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "sync-9" || obj["status"] != "success" || obj["error"] != nil {
		t.Errorf("result = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPost || last.Path != "/v2/apps/app-1/syncs" {
		t.Errorf("request = %s %s", last.Method, last.Path)
	}
	if body := decodeBody(t, last.Body); len(body) != 1 || body["url"] != "https://example.com/api/inngest" {
		t.Errorf("body = %v", body)
	}
}

func TestAppsSync_FailedSyncPrintsResult(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/syncs": jsonStatus(http.StatusUnprocessableEntity,
			`{"data":{"id":"sync-err","appId":"app-1","status":"error","error":{"code":"unreachable","message":"could not reach app"}},
			"errors":[{"code":"sync_failed","message":"sync failed"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "sync", "app-1", "--url", "https://example.com/api/inngest")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "syncing app")
	requireErrContains(t, err, "sync failed")
	obj := decodeObject(t, got)
	syncErr, _ := obj["error"].(map[string]any)
	if obj["id"] != "sync-err" || obj["status"] != "error" || syncErr["code"] != "unreachable" || syncErr["message"] != "could not reach app" {
		t.Errorf("failed sync result = %v", obj)
	}
}

func TestAppsSync_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/bad/syncs": jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"url is invalid"}]}`),
		"POST /v2/apps/app-1/syncs": jsonStatus(http.StatusUnprocessableEntity,
			`{"data":{"id":"sync-err","appId":"app-1","status":"error"},"errors":[{"code":"sync_failed","message":"sync failed"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "sync", "bad", "--url", "nope")
	requireErrContains(t, err, "url is invalid")
	if strings.TrimSpace(got) != "" {
		t.Errorf("no result to print without error data, got %q", got)
	}

	_, err = runCmd(t, NewAppsCmd(), "sync", "app-1")
	requireErrContains(t, err, "url")

	// A failure printing the sync result wins over the API error.
	err = appsRunClosedStdout(t, NewAppsCmd(), "sync", "app-1", "--url", "https://example.com")
	if err == nil || strings.Contains(err.Error(), "syncing app") {
		t.Errorf("err = %v, want the stdout write error", err)
	}
}

func TestAppsSyncs_List(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/syncs": jsonOK(`{"data":[` + appsSyncJSON + `],"page":{"cursor":"c-next","hasMore":true,"limit":5}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "syncs", "app-1", "--limit", "5", "--after", "c1")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "sync-1" || items[0]["appId"] != "app-1" {
		t.Errorf("items = %v", items)
	}
	if page["cursor"] != "c-next" || page["hasMore"] != true {
		t.Errorf("page = %v", page)
	}
	if q := url.Values(rec.last(t).Query); q.Get("limit") != "5" || q.Get("cursor") != "c1" {
		t.Errorf("query = %v", q)
	}

	_, err = runCmd(t, NewAppsCmd(), "syncs", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	if q := url.Values(rec.last(t).Query); q.Get("limit") != "20" || q.Has("cursor") {
		t.Errorf("default query = %v", q)
	}

	state.Output = testOutputTable
	got, stderr, err := runCmdStderr(t, NewAppsCmd(), "syncs", "app-1")
	if err != nil || !strings.Contains(got, "sync-1") || !strings.Contains(got, "STATUS") {
		t.Errorf("table: %v\n%s", err, got)
	}
	if !strings.Contains(stderr, "--after c-next") {
		t.Errorf("expected a next-page hint, got %q", stderr)
	}
}

func TestAppsSyncs_InvalidLimit(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewAppsCmd(), "syncs", "app-1", "--limit", "0")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--limit must be between 1 and 100")
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid limits must not send a request, got %d", n)
	}
}

func TestAppsSyncs_Get(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/syncs/sync-1": jsonOK(`{"data":` + appsSyncJSON + `}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAppsCmd(), "syncs", "app-1", "sync-1")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "sync-1" || obj["url"] != "https://example.com/api/inngest" {
		t.Errorf("sync = %v", obj)
	}
	if rec.last(t).Path != "/v2/apps/app-1/syncs/sync-1" {
		t.Errorf("path = %s", rec.last(t).Path)
	}
}

func TestAppsSyncs_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/apps/app-1/syncs": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewAppsCmd(), "syncs", "app-1")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing syncs")

	_, err = runCmd(t, NewAppsCmd(), "syncs", "app-1", "missing")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting sync")

	_, err = runCmd(t, NewAppsCmd(), "syncs")
	if err == nil {
		t.Error("syncs needs an app ID")
	}
	_, err = runCmd(t, NewAppsCmd(), "syncs", "a", "b", "c")
	if err == nil {
		t.Error("syncs takes at most two arguments")
	}
}
