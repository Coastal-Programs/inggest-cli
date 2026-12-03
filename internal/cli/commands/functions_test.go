package commands

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	functionsConfigJSON = `{"retries":{"value":3,"isDefault":true},
		"concurrency":[{"scope":"FUNCTION","limit":{"value":10,"isPlanLimit":true},"key":"event.data.user"},{"scope":"ACCOUNT"}],
		"rateLimit":{"limit":5,"period":"1m","key":"event.data.k"},
		"debounce":{"period":"5s"},
		"throttle":{"limit":2,"burst":1,"period":"10s","key":"event.data.t"},
		"eventsBatch":{"maxSize":50,"timeout":"5s"},
		"singleton":{"mode":"skip","key":"event.data.s"},
		"priority":"event.data.priority",
		"cancellations":[{"event":"user.deleted","timeout":"1h","condition":"async.data.id == event.data.id"},{"event":"user.cancel"}]}`
	functionsFnJSON = `{"id":"fn-1","name":"My Fn","slug":"app-1-fn-1",
		"triggers":[{"type":"EVENT","value":"user.signup","if":"event.data.x == 1"},{"type":"CRON","value":"0 * * * *"}],
		"failureHandler":{"slug":"app-1-fn-1-failure"},
		"configuration":` + functionsConfigJSON + `}`
	functionsAppsPage  = `{"data":[{"id":"app-1","name":"App One"},{"id":"app-2"}],"page":{"hasMore":false}}`
	functionsApp1Fns   = `{"data":[` + functionsFnJSON + `,{"id":"fn-2","name":"Paused Fn","slug":"app-1-fn-2","isPaused":true}],"page":{"hasMore":false}}`
	functionsApp2Fns   = `{"data":[{"id":"fn-3","name":"Old Fn","slug":"app-2-fn-3","isArchived":true}],"page":{"hasMore":false}}`
	functionsInvokeOK  = `{"data":{"runId":"01RUN1"}}`
	functionsPauseBulk = `{"data":[{"functionId":"fn-1","function":{"id":"fn-1","isPaused":true}},
		{"functionId":"fn-2","error":{"code":"not_found","message":"function not found"}}]}`
)

// functionsRunJSON returns a v2 run body with the given status.
func functionsRunJSON(id, status string) string {
	return `{"data":{"id":"` + id + `","status":"` + status + `","function":{"id":"fn-1","name":"My Fn"}}}`
}

// functionsAllAppsHandlers serves the list endpoints used to search every app.
func functionsAllAppsHandlers() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /v2/apps":                 jsonOK(functionsAppsPage),
		"GET /v2/apps/app-1/functions": jsonOK(functionsApp1Fns),
		"GET /v2/apps/app-2/functions": jsonOK(functionsApp2Fns),
	}
}

// runCmdClosedStdout runs cmd with os.Stdout pointing at a closed file,
// so any output write fails.
func TestFunctionsCmdHasSubcommands(t *testing.T) {
	cmd := NewFunctionsCmd()
	for _, name := range []string{"list", "get", "config", "invoke", "pause", "resume", "replay", "cancel-runs"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if cmd.Aliases[0] != "fn" {
		t.Errorf("aliases = %v", cmd.Aliases)
	}
	if _, err := runCmd(t, NewFunctionsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestFunctionsList_AllApps(t *testing.T) {
	srv, rec := newMockServer(t, functionsAllAppsHandlers())
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 3 || page["hasMore"] != false {
		t.Fatalf("items = %v page = %v", items, page)
	}
	if app, _ := items[0]["app"].(map[string]any); app["name"] != "App One" || items[2]["isArchived"] != true {
		t.Errorf("items = %v", items)
	}
	reqs := rec.all()
	if len(reqs) != 3 || reqs[0].Path != "/v2/apps" || reqs[0].Query["limit"][0] != "100" {
		t.Errorf("requests = %+v", reqs)
	}
	if reqs[0].Auth == "" {
		t.Error("cloud requests must carry a credential")
	}
}

func TestFunctionsList_Table(t *testing.T) {
	srv, _ := newMockServer(t, functionsAllAppsHandlers())
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, err := runCmd(t, NewFunctionsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NAME", "TRIGGER", "STATUS", "My Fn", "EVENT:user.signup, CRON:0 * * * *",
		"active", "paused", "archived", "app-2"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
}

func TestFunctionsList_OneApp(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1":           jsonOK(`{"data":{"id":"app-1","name":"App One"}}`),
		"GET /v2/apps/app-1/functions": jsonOK(functionsApp1Fns),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "list", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	for _, it := range items {
		if app, _ := it["app"].(map[string]any); app["name"] != "App One" {
			t.Errorf("app not attached: %v", it)
		}
	}
	if paths := []string{rec.all()[0].Path, rec.all()[1].Path}; paths[0] != "/v2/apps/app-1" || paths[1] != "/v2/apps/app-1/functions" {
		t.Errorf("paths = %v", paths)
	}
}

func TestFunctionsList_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps":                jsonStatus(http.StatusUnauthorized, v2Unauthorized),
		"GET /v2/apps/ok":             jsonOK(`{"data":{"id":"ok"}}`),
		"GET /v2/apps/ok/functions":   jsonStatus(http.StatusForbidden, v2Unauthorized),
		"GET /v2/apps/gone":           jsonStatus(http.StatusNotFound, v2NotFound),
		"GET /v2/apps/gone/functions": jsonOK(`{"data":[]}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewFunctionsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing functions")

	_, err = runCmd(t, NewFunctionsCmd(), "list", "--app", "gone")
	requireExit(t, err, clierr.ExitNotFound)

	_, err = runCmd(t, NewFunctionsCmd(), "list", "--app", "ok")
	requireExit(t, err, clierr.ExitAuth)

	_, err = runCmd(t, NewFunctionsCmd(), "list", "extra")
	if err == nil {
		t.Error("list takes no arguments")
	}
}

func TestFunctionsList_AppFunctionsErrorWhileSearching(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps":                 jsonOK(functionsAppsPage),
		"GET /v2/apps/app-1/functions": jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewFunctionsCmd(), "list")
	requireErrContains(t, err, "bad request")
}

func TestFunctionsRows_NoApp(t *testing.T) {
	rows := functionRows([]inngest.Function{{ID: "f", Name: "F"}})
	if len(rows) != 1 || rows[0].App != "" || rows[0].Trigger != "" || rows[0].Status != "active" {
		t.Errorf("rows = %+v", rows)
	}
}

func TestFunctionsGet_WithApp(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/app-1-fn-1": jsonOK(`{"data":` + functionsFnJSON + `}`),
		"GET /v2/apps/app-1":                      jsonOK(`{"data":{"id":"app-1","name":"App One","functionCount":2}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "get", "app-1-fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	fn := decodeObject(t, got)
	if fn["id"] != "fn-1" || fn["configuration"] == nil {
		t.Errorf("fn = %v", fn)
	}
	// The app is fetched in full, not printed as a zero-valued {"id"} reference.
	if app, _ := fn["app"].(map[string]any); app["id"] != "app-1" || app["name"] != "App One" || app["functionCount"] != float64(2) {
		t.Errorf("app = %v, want the full app-1", fn["app"])
	}
	reqs := rec.all()
	if len(reqs) != 2 || reqs[0].Path != "/v2/apps/app-1/functions/app-1-fn-1" || reqs[1].Path != "/v2/apps/app-1" {
		t.Errorf("an app-prefixed slug must be sent verbatim and the app fetched once, got %+v", reqs)
	}
}

func TestFunctionsGet_WithAppKeepsFullApp(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1": jsonOK(`{"data":{"id":"fn-1","app":{"id":"app-1","name":"App One"}}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "get", "fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	if app, _ := decodeObject(t, got)["app"].(map[string]any); app["name"] != "App One" || len(rec.all()) != 1 {
		t.Errorf("a full app must be kept without another request: app = %v, requests = %d", app, len(rec.all()))
	}
}

func TestFunctionsGet_AppLookupFails(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1": jsonOK(`{"data":` + functionsFnJSON + `}`),
		"GET /v2/apps/app-1":                jsonStatus(http.StatusForbidden, `{"errors":[{"code":"forbidden","message":"nope"}]}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewFunctionsCmd(), "get", "fn-1", "--app", "app-1")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "getting function app")
}

func TestFunctionsGet_SearchAllApps(t *testing.T) {
	srv, _ := newMockServer(t, functionsAllAppsHandlers())
	setupCloudState(t, srv.URL)

	for ref, want := range map[string]string{"fn-3": "fn-3", "app-1-fn-2": "fn-2", "app-2-fn-3": "fn-3"} {
		got, err := runCmd(t, NewFunctionsCmd(), "get", ref)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		if id := decodeObject(t, got)["id"]; id != want {
			t.Errorf("get %s = %v, want %s", ref, id, want)
		}
	}

	_, err := runCmd(t, NewFunctionsCmd(), "get", "nope")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting function")
}

func TestFunctionsGet_TextDetail(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1": jsonOK(`{"data":` + functionsFnJSON + `}`),
		"GET /v2/apps/app-1":                jsonOK(`{"data":{"id":"app-1","name":"App One"}}`),
		"GET /v2/apps/app-1/functions/fn-2": jsonOK(`{"data":{"id":"fn-2","name":"Bare","slug":"s","isPaused":true,"app":{"id":"app-1","name":"App One"},
			"configuration":{"retries":{"value":5}}}}`),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, err := runCmd(t, NewFunctionsCmd(), "get", "fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Name:        My Fn", "Slug:        app-1-fn-1", "Status:      active", "App:         App One",
		"On failure:  app-1-fn-1-failure", "Triggers:", "  - EVENT: user.signup (if event.data.x == 1)", "  - CRON: 0 * * * *\n",
		"Configuration:", "Retries:       3 (default)",
		"Concurrency:", "    - scope: FUNCTION, limit: 10 (plan limit), key: event.data.user", "    - scope: ACCOUNT, limit: 0\n",
		"Rate Limit:    5 per 1m (key: event.data.k)", "Debounce:      5s\n",
		"Throttle:      limit: 2, burst: 1, period: 10s (key: event.data.t)",
		"Events Batch:  maxSize: 50, timeout: 5s\n", "Singleton:     skip (key: event.data.s)",
		"Priority:      event.data.priority",
		"Cancel:        on user.deleted, timeout 1h, if async.data.id == event.data.id", "Cancel:        on user.cancel\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("detail missing %q:\n%s", want, got)
		}
	}

	got, err = runCmd(t, NewFunctionsCmd(), "get", "fn-2", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Status:      paused", "App:         App One", "Retries:       5\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"On failure", "Triggers:", "(default)", "Concurrency"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("detail should not contain %q:\n%s", unwanted, got)
		}
	}

	output.SetFields([]string{"id"})
	got, err = runCmd(t, NewFunctionsCmd(), "get", "fn-1", "--app", "app-1")
	if err != nil || strings.Contains(got, "Name:") || !strings.Contains(got, "id: fn-1") {
		t.Errorf("--fields should bypass the detail view: %q (%v)", got, err)
	}
}

func TestFunctionsConfig(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1":       jsonOK(`{"data":` + functionsFnJSON + `}`),
		"GET /v2/apps/app-1/functions/app-1-fn-1": jsonOK(`{"data":` + functionsFnJSON + `}`),
		"GET /v2/apps/app-1/functions/bare":       jsonOK(`{"data":{"id":"bare","name":"Bare"}}`),
		"GET /v2/apps/app-1/functions/bad":        jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "config", "app-1-fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	if len(obj) != 5 || obj["id"] != "fn-1" || obj["slug"] != "app-1-fn-1" || obj["name"] != "My Fn" {
		t.Errorf("config = %v", obj)
	}
	if fh, _ := obj["failureHandler"].(map[string]any); fh["slug"] != "app-1-fn-1-failure" {
		t.Errorf("failureHandler = %v", obj["failureHandler"])
	}
	cfg, _ := obj["configuration"].(map[string]any)
	if s, _ := cfg["singleton"].(map[string]any); s["mode"] != "skip" {
		t.Errorf("configuration = %v", cfg)
	}
	if c, _ := cfg["concurrency"].([]any); len(c) != 2 {
		t.Errorf("concurrency = %v", cfg["concurrency"])
	}
	if p := rec.last(t).Path; p != "/v2/apps/app-1/functions/app-1-fn-1" {
		t.Errorf("path = %s", p)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "config", "bad", "--app", "app-1")
	requireErrContains(t, err, "getting function config")

	state.Output = testOutputText
	got, err = runCmd(t, NewFunctionsCmd(), "config", "fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Configuration for fn-1:", "Singleton:     skip (key: event.data.s)", "Cancel:", "(plan limit)"} {
		if !strings.Contains(got, want) {
			t.Errorf("config text missing %q:\n%s", want, got)
		}
	}

	got, err = runCmd(t, NewFunctionsCmd(), "config", "bare", "--app", "app-1")
	if err != nil || strings.TrimSpace(got) != "No configuration for bare" {
		t.Errorf("bare config = %q (%v)", got, err)
	}

	output.SetFields([]string{"id"})
	got, err = runCmd(t, NewFunctionsCmd(), "config", "fn-1", "--app", "app-1")
	if err != nil || strings.TrimSpace(got) != "id: fn-1" {
		t.Errorf("--fields should bypass the text view: %q (%v)", got, err)
	}
}

func TestFunctionsConfig_SearchAllApps(t *testing.T) {
	srv, _ := newMockServer(t, functionsAllAppsHandlers())
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "config", "app-1-fn-1")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "fn-1" || obj["configuration"] == nil {
		t.Errorf("config = %v", obj)
	}
}

func TestFunctionsInvoke(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1":         jsonOK(`{"data":` + functionsFnJSON + `}`),
		"POST /v2/apps/app-1/functions/fn-1/invoke": jsonOK(functionsInvokeOK),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--data", `{"user":"u1"}`, "--idempotency-key", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["runId"] != "01RUN1" || obj["duplicate"] != nil {
		t.Errorf("result = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPost || last.Path != "/v2/apps/app-1/functions/fn-1/invoke" {
		t.Errorf("request = %s %s", last.Method, last.Path)
	}
	if last.Body != `{"data":{"user":"u1"},"idempotencyKey":"k1"}` {
		t.Errorf("body = %s", last.Body)
	}

	// No data yields an empty object and no idempotency key.
	if _, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1"); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{}}` {
		t.Errorf("empty body = %s", body)
	}

	file := t.TempDir() + "/data.json"
	writeFile(t, file, `{"from":"file"}`)
	if _, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--data-file", file); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{"from":"file"}}` {
		t.Errorf("file body = %s", body)
	}

	setStdin(t, `{"from":"stdin"}`)
	if _, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--data-file", "-"); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{"from":"stdin"}}` {
		t.Errorf("stdin body = %s", body)
	}
}

func TestFunctionsInvoke_SearchesAppsWithoutApp(t *testing.T) {
	handlers := functionsAllAppsHandlers()
	handlers["POST /v2/apps/app-2/functions/fn-3/invoke"] = jsonOK(`{"data":{"runId":"01RUN3"}}`)
	srv, rec := newMockServer(t, handlers)
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "invoke", "app-2-fn-3")
	if err != nil {
		t.Fatal(err)
	}
	if decodeObject(t, got)["runId"] != "01RUN3" || rec.last(t).Path != "/v2/apps/app-2/functions/fn-3/invoke" {
		t.Errorf("result = %s, path = %s", got, rec.last(t).Path)
	}
}

func TestFunctionsInvoke_Validation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	for _, args := range [][]string{
		{"--data", `[1,2]`},
		{"--data", `"str"`},
		{"--data", `{bad`},
		{"--data", `{}`, "--data-file", "x.json"},
	} {
		_, err := runCmd(t, NewFunctionsCmd(), append([]string{"invoke", "fn-1", "--app", "app-1"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	_, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--data-file", t.TempDir()+"/missing.json")
	requireErrContains(t, err, "reading")
	if len(rec.all()) != 0 {
		t.Errorf("invalid input must not reach the API: %+v", rec.all())
	}
	_, err = runCmd(t, NewFunctionsCmd(), "invoke")
	if err == nil {
		t.Error("invoke requires a function argument")
	}
}

func TestFunctionsInvoke_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1":         jsonOK(`{"data":{"id":"fn-1"}}`),
		"GET /v2/apps/app-1/functions/missing":      jsonStatus(http.StatusNotFound, v2NotFound),
		"POST /v2/apps/app-1/functions/fn-1/invoke": jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"data too large"}]}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewFunctionsCmd(), "invoke", "missing", "--app", "app-1")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "resolving function")

	_, err = runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1")
	requireErrContains(t, err, "invoking function")
	requireErrContains(t, err, "data too large")
}

func TestFunctionsInvoke_Duplicate(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1": jsonOK(`{"data":{"id":"fn-1"}}`),
		"POST /v2/apps/app-1/functions/fn-1/invoke": jsonStatus(http.StatusConflict,
			`{"errors":[{"code":"idempotency_conflict","message":"already invoked"}],"data":{"runId":"01RUN0"}}`),
		"GET /v2/apps/app-1/functions/fn-2": jsonOK(`{"data":{"id":"fn-2"}}`),
		"POST /v2/apps/app-1/functions/fn-2/invoke": jsonStatus(http.StatusConflict,
			`{"errors":[{"code":"idempotency_conflict","message":"already invoked"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--idempotency-key", "k1")
	if err != nil {
		t.Fatalf("a duplicate invocation must succeed: %v", err)
	}
	if obj := decodeObject(t, got); obj["runId"] != "01RUN0" || obj["duplicate"] != true {
		t.Errorf("result = %v", obj)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "invoke", "fn-2", "--app", "app-1", "--idempotency-key", "k1")
	requireExit(t, err, clierr.ExitConflict)
}

func TestFunctionsInvoke_Wait(t *testing.T) {
	var polls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/*": func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimPrefix(r.URL.Path, "/v2/apps/app-1/functions/")
			jsonOK(`{"data":{"id":"`+id+`"}}`)(w, r)
		},
		"POST /v2/apps/app-1/functions/ok/invoke":     jsonOK(`{"data":{"runId":"r-ok"}}`),
		"POST /v2/apps/app-1/functions/fail/invoke":   jsonOK(`{"data":{"runId":"r-fail"}}`),
		"POST /v2/apps/app-1/functions/slow/invoke":   jsonOK(`{"data":{"runId":"r-slow"}}`),
		"POST /v2/apps/app-1/functions/lost/invoke":   jsonOK(`{"data":{"runId":"r-lost"}}`),
		"POST /v2/apps/app-1/functions/vanish/invoke": jsonOK(`{"data":{"runId":"r-vanish"}}`),
		"GET /v2/runs/r-ok": func(w http.ResponseWriter, r *http.Request) {
			if polls.Add(1) < 3 {
				jsonOK(functionsRunJSON("r-ok", "RUNNING"))(w, r)
				return
			}
			jsonOK(functionsRunJSON("r-ok", "COMPLETED"))(w, r)
		},
		"GET /v2/runs/r-fail":   jsonOK(functionsRunJSON("r-fail", "FAILED")),
		"GET /v2/runs/r-slow":   jsonOK(functionsRunJSON("r-slow", "QUEUED")),
		"GET /v2/runs/r-lost":   jsonStatus(http.StatusNotFound, v2NotFound),
		"GET /v2/runs/r-vanish": func(w http.ResponseWriter, r *http.Request) { jsonOK(functionsRunJSON("r-vanish", "RUNNING"))(w, r) },
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "invoke", "ok", "--app", "app-1", "--wait")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "r-ok" || obj["status"] != "COMPLETED" || polls.Load() != 3 {
		t.Errorf("run = %v after %d polls", obj, polls.Load())
	}
	if q := rec.last(t).Query["include"]; len(q) != 1 || q[0] != "output" {
		t.Errorf("run poll include = %v", q)
	}

	got, err = runCmd(t, NewFunctionsCmd(), "invoke", "fail", "--app", "app-1", "--wait")
	requireExit(t, err, clierr.ExitCheckFailed)
	if decodeObject(t, got)["status"] != "FAILED" {
		t.Errorf("the failed run must still be printed: %s", got)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "invoke", "slow", "--app", "app-1", "--wait", "--wait-timeout", "20ms")
	requireExit(t, err, clierr.ExitNetwork)
	requireErrContains(t, err, "r-slow")

	_, err = runCmd(t, NewFunctionsCmd(), "invoke", "lost", "--app", "app-1", "--wait")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting run")

	state.Output = testOutputText
	got, err = runCmd(t, NewFunctionsCmd(), "invoke", "fail", "--app", "app-1", "--wait")
	requireExit(t, err, clierr.ExitCheckFailed)
	if !strings.Contains(got, "Run ID:") || !strings.Contains(got, "FAILED") {
		t.Errorf("text detail = %q", got)
	}
}

func TestFunctionsInvoke_WaitPrintError(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn-1":         jsonOK(`{"data":{"id":"fn-1"}}`),
		"POST /v2/apps/app-1/functions/fn-1/invoke": jsonOK(functionsInvokeOK),
		"GET /v2/runs/01RUN1":                       jsonOK(functionsRunJSON("01RUN1", "COMPLETED")),
	})
	setupCloudState(t, srv.URL)

	err := runCmdClosedStdout(t, NewFunctionsCmd(), "invoke", "fn-1", "--app", "app-1", "--wait")
	if err == nil || exitCode(err) == clierr.ExitCheckFailed {
		t.Errorf("a failed write must surface as an error, got %v", err)
	}
}

func TestFunctionsMutationsPreserveAppPrefixedID(t *testing.T) {
	for _, tc := range []struct {
		command  string
		endpoint string
		flags    []string
	}{
		{command: "pause", endpoint: "pause"},
		{command: "resume", endpoint: "resume"},
		{command: "replay", endpoint: "replays", flags: []string{"--since", "1h"}},
		{command: "cancel-runs", endpoint: "cancellations", flags: []string{"--since", "1h"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			path := "/v2/apps/app-1/functions/app-1-sync/" + tc.endpoint
			srv, rec := newMockServer(t, map[string]http.HandlerFunc{
				"POST " + path: jsonOK(`{"data":{"id":"app-1-sync"}}`),
			})
			setupCloudState(t, srv.URL)

			args := append([]string{tc.command, "app-1-sync", "--app", "app-1", "--yes"}, tc.flags...)
			if _, err := runCmd(t, NewFunctionsCmd(), args...); err != nil {
				t.Fatal(err)
			}
			if got := rec.last(t).Path; got != path {
				t.Errorf("path = %q, want %q", got, path)
			}
		})
	}
}

func TestFunctionsPause_Single(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/fn-1/pause":  jsonOK(`{"data":{"id":"fn-1","name":"My Fn","isPaused":true}}`),
		"POST /v2/apps/app-1/functions/fn-1/resume": jsonOK(`{"data":{"id":"fn-1","name":"My Fn","isPaused":false}}`),
		"POST /v2/apps/app-1/functions/gone/pause":  jsonStatus(http.StatusNotFound, v2NotFound),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "--app", "app-1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "fn-1" || obj["isPaused"] != true {
		t.Errorf("result = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPost || last.Path != "/v2/apps/app-1/functions/fn-1/pause" || last.Body != "" {
		t.Errorf("request = %s %s body %q (want no body)", last.Method, last.Path, last.Body)
	}

	got, err = runCmd(t, NewFunctionsCmd(), "resume", "fn-1", "--app", "app-1", "-y")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["isPaused"] != false {
		t.Errorf("result = %v", obj)
	}
	if last := rec.last(t); last.Path != "/v2/apps/app-1/functions/fn-1/resume" || last.Body != "" {
		t.Errorf("request = %s body %q", last.Path, last.Body)
	}

	if _, err := runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "--app", "app-1", "--force"); err != nil {
		t.Errorf("--force alias: %v", err)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "pause", "gone", "--app", "app-1", "--yes")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "pause function")
}

func TestFunctionsPause_Bulk(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/resume": jsonOK(`{"data":[{"functionId":"app-1-fn-1","function":{"id":"app-1-fn-1"}},{"functionId":"fn-1","function":{"id":"fn-1"}}]}`),
		"POST /v2/apps/app-1/functions/pause":  jsonOK(functionsPauseBulk),
		"POST /v2/apps/bad/functions/pause":    jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "resume", "app-1-fn-1", "fn-1", "--app", "app-1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := decodeList(t, got); len(items) != 2 || items[0]["functionId"] != "app-1-fn-1" || items[1]["functionId"] != "fn-1" {
		t.Errorf("items = %v", items)
	}
	if body := rec.last(t).Body; body != `{"functionIds":["app-1-fn-1","fn-1"]}` {
		t.Errorf("bulk body = %s", body)
	}

	got, err = runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "fn-2", "--app", "app-1", "--yes")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "could not pause 1 of 2 functions: fn-2: function not found")
	items, _ := decodeList(t, got)
	if len(items) != 2 || items[1]["error"] == nil {
		t.Errorf("results must be printed before failing: %v", items)
	}
	if p := rec.last(t).Path; p != "/v2/apps/app-1/functions/pause" {
		t.Errorf("path = %s", p)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "fn-2", "--app", "bad", "--yes")
	requireErrContains(t, err, "pause functions")
	requireErrContains(t, err, "bad request")
}

func TestFunctionsPause_BulkPrintError(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/pause": jsonOK(functionsPauseBulk),
	})
	setupCloudState(t, srv.URL)

	err := runCmdClosedStdout(t, NewFunctionsCmd(), "pause", "fn-1", "fn-2", "--app", "app-1", "--yes")
	if err == nil || strings.Contains(err.Error(), "could not pause") {
		t.Errorf("the write error must be returned before the per-item summary, got %v", err)
	}
}

func TestFunctionsPause_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/fn-1/pause": jsonOK(`{"data":{"id":"fn-1","isPaused":true}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "fn-2", "--app", "app-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "pause functions" || req["appId"] != "app-1" {
		t.Errorf("dry run = %v", obj)
	}
	if ids, _ := req["functionIds"].([]any); len(ids) != 2 {
		t.Errorf("functionIds = %v", req["functionIds"])
	}
	got, err = runCmd(t, NewFunctionsCmd(), "resume", "fn-1", "--app", "app-1", "--dry-run")
	if err != nil || decodeObject(t, got)["action"] != "resume functions" {
		t.Errorf("resume dry run: %v %s", err, got)
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "--app", "app-1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "pause 1 function(s) in app app-1")
	requireErrContains(t, err, "--yes")

	setInteractive(t, true)
	setStdin(t, "n\n")
	_, stderr, err := runCmdStderr(t, NewFunctionsCmd(), "pause", "fn-1", "--app", "app-1")
	requireErrContains(t, err, "aborted")
	if !strings.Contains(stderr, "Pause 1 function(s) in app app-1? [y/N]") {
		t.Errorf("prompt = %q", stderr)
	}
	if len(rec.all()) != 0 {
		t.Errorf("dry runs and declined prompts must not call the API: %+v", rec.all())
	}

	setStdin(t, "y\n")
	if _, _, err := runCmdStderr(t, NewFunctionsCmd(), "pause", "fn-1", "--app", "app-1"); err != nil || len(rec.all()) != 1 {
		t.Fatalf("confirmed pause: %v", err)
	}
}

func TestFunctionsPause_Validation(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	_, err := runCmd(t, NewFunctionsCmd(), "pause", "fn-1", "--yes")
	requireErrContains(t, err, `"app"`)
	_, err = runCmd(t, NewFunctionsCmd(), "resume", "--app", "app-1", "--yes")
	if err == nil {
		t.Error("resume requires at least one function")
	}
}

func TestFunctionsReplay(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/fn-1/replays": jsonOK(`{"data":{"id":"rp1","name":"nightly","functionId":"fn-1","statuses":["COMPLETED","FAILED"]}}`),
		"POST /v2/apps/app-1/functions/bad/replays":  jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"name too short"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--until", "2024-01-02T00:00:00+02:00", "--status", "completed, failed", "--name", "nightly", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "rp1" || obj["functionId"] != "fn-1" {
		t.Errorf("replay = %v", obj)
	}
	last := rec.last(t)
	if last.Path != "/v2/apps/app-1/functions/fn-1/replays" {
		t.Errorf("path = %s", last.Path)
	}
	if last.Body != `{"name":"nightly","from":"2024-01-01T00:00:00Z","until":"2024-01-01T22:00:00Z","statuses":["COMPLETED","FAILED"]}` {
		t.Errorf("body = %s", last.Body)
	}

	if _, err := runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "1h", "-y"); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, rec.last(t).Body)
	if name, _ := body["name"].(string); !strings.HasPrefix(name, "inngest-cli replay ") {
		t.Errorf("default name = %q", name)
	}
	if st, _ := body["statuses"].([]any); len(st) != 1 || st[0] != "FAILED" {
		t.Errorf("default statuses = %v", body["statuses"])
	}
	if body["from"] == nil || body["until"] == nil || body["from"] == body["until"] {
		t.Errorf("from/until = %v / %v", body["from"], body["until"])
	}
	if from, _ := body["from"].(string); !strings.HasSuffix(from, "Z") {
		t.Errorf("times must be UTC: %v", body["from"])
	}

	if _, err := runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "1h", "--status", "all", "-y"); err != nil {
		t.Fatal(err)
	}
	if st, _ := decodeBody(t, rec.last(t).Body)["statuses"].([]any); len(st) != 1 || st[0] != "ALL" {
		t.Errorf("ALL statuses = %v", st)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "replay", "bad", "--app", "app-1", "--since", "1h", "--yes")
	requireErrContains(t, err, "replaying runs")
	requireErrContains(t, err, "name too short")
}

func TestFunctionsReplay_Validation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	for _, args := range []string{
		"",
		"--since bogus",
		"--since 1h --until bogus",
		"--since 1h --until 2h",
		"--since 1h --status DONE",
		"--since 1h --status ,",
		"--since 1h --status ALL,FAILED",
		"--since 1h --status FAILED,ALL",
		"--since 1h --status COMPLETED,FAILED,CANCELLED,SKIPPED_PAUSED,FAILED,COMPLETED",
	} {
		_, err := runCmd(t, NewFunctionsCmd(), append([]string{"replay", "fn-1", "--app", "app-1", "--yes"}, strings.Fields(args)...)...)
		if exitCode(err) != clierr.ExitUsage {
			t.Errorf("%q: err = %v, want a usage error", args, err)
		}
	}
	_, err := runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "1h", "--status", "", "--yes")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "1–5 statuses")
	_, err = runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--since", "1h", "--yes")
	requireErrContains(t, err, `"app"`)
	if len(rec.all()) != 0 {
		t.Errorf("invalid input must not reach the API: %+v", rec.all())
	}
}

func TestFunctionsReplay_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--until", "2024-01-02T00:00:00Z", "--name", "preview", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	replay, _ := req["replay"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "replay runs" || req["appId"] != "app-1" || req["functionId"] != "fn-1" {
		t.Errorf("dry run = %v", obj)
	}
	if replay["name"] != "preview" || replay["from"] != "2024-01-01T00:00:00Z" || replay["until"] != "2024-01-02T00:00:00Z" {
		t.Errorf("replay = %v", replay)
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewFunctionsCmd(), "replay", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--until", "2024-01-02T00:00:00Z")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "replay FAILED runs of fn-1 queued 2024-01-01T00:00:00Z – 2024-01-02T00:00:00Z")
	if len(rec.all()) != 0 {
		t.Errorf("dry runs and refusals must not call the API: %+v", rec.all())
	}
}

func TestFunctionsCancelRuns(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/apps/app-1/functions/fn-1/cancellations": jsonOK(`{"data":{"id":"c1","functionId":"fn-1","name":"cleanup","if":"event.data.x == 1"}}`),
		"POST /v2/apps/app-1/functions/bad/cancellations":  jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"invalid expression"}]}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "cancel-runs", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--until", "2024-01-02T00:00:00Z", "--if", "event.data.x == 1", "--name", "cleanup", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "c1" || obj["if"] != "event.data.x == 1" {
		t.Errorf("cancellation = %v", obj)
	}
	last := rec.last(t)
	if last.Path != "/v2/apps/app-1/functions/fn-1/cancellations" {
		t.Errorf("path = %s", last.Path)
	}
	if last.Body != `{"from":"2024-01-01T00:00:00Z","until":"2024-01-02T00:00:00Z","if":"event.data.x == 1","name":"cleanup"}` {
		t.Errorf("body = %s", last.Body)
	}

	if _, err := runCmd(t, NewFunctionsCmd(), "cancel-runs", "fn-1", "--app", "app-1", "--since", "30m", "-y"); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, rec.last(t).Body)
	if len(body) != 2 || body["from"] == nil || body["until"] == nil {
		t.Errorf("minimal body = %v", body)
	}

	_, err = runCmd(t, NewFunctionsCmd(), "cancel-runs", "bad", "--app", "app-1", "--since", "1h", "--yes")
	requireErrContains(t, err, "cancelling runs")
	requireErrContains(t, err, "invalid expression")
}

func TestFunctionsCancelRuns_ValidationConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	for _, args := range []string{"", "--since nope", "--since 1h --until 2h"} {
		_, err := runCmd(t, NewFunctionsCmd(), append([]string{"cancel-runs", "fn-1", "--app", "app-1", "--yes"}, strings.Fields(args)...)...)
		if exitCode(err) != clierr.ExitUsage {
			t.Errorf("%q: err = %v, want a usage error", args, err)
		}
	}
	_, err := runCmd(t, NewFunctionsCmd(), "cancel-runs", "fn-1", "--since", "1h", "--yes")
	requireErrContains(t, err, `"app"`)

	got, err := runCmd(t, NewFunctionsCmd(), "cancel-runs", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--if", "event.data.x == 1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	c, _ := req["cancellation"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "cancel runs" || req["functionId"] != "fn-1" || req["appId"] != "app-1" {
		t.Errorf("dry run = %v", obj)
	}
	if c["from"] != "2024-01-01T00:00:00Z" || c["until"] == nil || c["if"] != "event.data.x == 1" {
		t.Errorf("cancellation = %v", c)
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewFunctionsCmd(), "cancel-runs", "fn-1", "--app", "app-1", "--since", "2024-01-01T00:00:00Z",
		"--until", "2024-01-02T00:00:00Z")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "cancel runs of fn-1 started 2024-01-01T00:00:00Z – 2024-01-02T00:00:00Z")
	if len(rec.all()) != 0 {
		t.Errorf("invalid input, dry runs and refusals must not call the API: %+v", rec.all())
	}
}

func TestFunctionsDevMode(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /api/v2/apps/app-1/functions/fn-1": jsonOK(`{"data":{"id":"fn-1","name":"Dev Fn","app":{"id":"app-1"}}}`),
		"GET /api/v2/apps/app-1":                jsonOK(`{"data":{"id":"app-1","name":"app-1","functionCount":1}}`),
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewFunctionsCmd(), "get", "fn-1", "--app", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	fn := decodeObject(t, got)
	if app, _ := fn["app"].(map[string]any); fn["name"] != "Dev Fn" || app["functionCount"] != float64(1) || rec.last(t).Auth != "" {
		t.Errorf("dev get = %s (auth %q)", got, rec.last(t).Auth)
	}
}
