package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

const (
	eventsV2EventJSON = `{"id":"01EVT1","name":"user.signup","receivedAt":"2024-06-15T12:00:00Z","occurredAt":"2024-06-15T11:59:59Z",
		"idempotencyKey":"idem-1","version":"2024-01-01","source":{"id":"src-1","name":"webhook"},"payload":{"data":{"plan":"pro"}}}`
	eventsListPage = `{"data":[` + eventsV2EventJSON + `,{"id":"01EVT2","name":"user.login"}],"page":{"cursor":"ev-next","hasMore":true,"limit":20}}`
	eventsLastPage = `{"data":[{"id":"01EVT3","name":"user.logout"}],"page":{"hasMore":false}}`
	eventsRunsPage = `{"data":[{"id":"01RUN1","status":"COMPLETED","function":{"id":"fn-1","name":"My Fn","app":{"id":"app-1"}},
		"trigger":{"eventName":"user.signup","eventIds":["01EVT1"]},"output":{"ok":true}}],"page":{"hasMore":false}}`
	eventsSentREST = `{"data":{"eventId":"01EVT1"}}`
	eventsSentAPI  = `{"ids":["01EVT1"],"status":200}`
	eventsKey      = "evkey-test-123"
)

// eventsSeedPattern is the x-inngest-event-id-seed format: "<unix ms>,<base64>".
var eventsSeedPattern = regexp.MustCompile(`^\d{13},[A-Za-z0-9+/]+=*$`)

// eventsUseEventAPI configures an event key and points the Event API
// (INNGEST_EVENT_API_BASE_URL) at its own mock server. It returns that
// server's recorder and a func reporting the last x-inngest-event-id-seed.
func eventsUseEventAPI(t *testing.T, handler http.HandlerFunc) (*recorder, func() string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seed string
	)
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /e/" + eventsKey: func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seed = r.Header.Get("X-Inngest-Event-Id-Seed")
			mu.Unlock()
			handler(w, r)
		},
	})
	t.Setenv("INNGEST_EVENT_KEY", eventsKey)
	t.Setenv("INNGEST_EVENT_API_BASE_URL", srv.URL)
	return rec, func() string {
		mu.Lock()
		defer mu.Unlock()
		return seed
	}
}

// eventsRequireSent checks the "events send" result object: exactly {"name","ids"}.
func eventsRequireSent(t *testing.T, out, name string, ids ...string) {
	t.Helper()
	obj := decodeObject(t, out)
	if len(obj) != 2 || obj["name"] != name || fmt.Sprint(obj["ids"]) != fmt.Sprint(ids) {
		t.Errorf("send result = %v, want {name:%s ids:%v}", obj, name, ids)
	}
}

// eventsData returns the "data" object of a recorded event body.
func eventsData(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("event body has no data object: %v", body)
	}
	return data
}

func TestEventsCmdHasSubcommands(t *testing.T) {
	cmd := NewEventsCmd()
	for _, name := range []string{"send", "send-batch", "get", "list", "types"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewEventsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestEventsParseEventTS(t *testing.T) {
	before := time.Now().UnixMilli()
	got, err := parseEventTS("")
	if err != nil || got < before || got > time.Now().UnixMilli() {
		t.Errorf("empty ts = %d (%v), want now", got, err)
	}
	for in, want := range map[string]int64{
		"1700000000000":             1700000000000,
		"2024-01-01T00:00:00Z":      1704067200000,
		"2024-01-01T02:00:00+02:00": 1704067200000,
	} {
		if got, err := parseEventTS(in); err != nil || got != want {
			t.Errorf("parseEventTS(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"yesterday", "2024-01-01", "1.5"} {
		_, err := parseEventTS(in)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "invalid --ts")
	}
}

func TestEventsSend_REST(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/events": jsonOK(eventsSentREST)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "send", "user.signup", "--data", `{"plan":"pro"}`, "--id", "idem-1", "--ts", "2024-01-01T00:00:00Z")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	eventsRequireSent(t, got, "user.signup", "01EVT1")

	req := rec.last(t)
	if req.Method != http.MethodPost || req.Path != "/v2/events" || req.Auth == "" {
		t.Errorf("request = %s %s (auth %q), want an authenticated POST /v2/events", req.Method, req.Path, req.Auth)
	}
	body := decodeBody(t, req.Body)
	if body["name"] != "user.signup" || eventsData(t, body)["plan"] != "pro" || body["id"] != "idem-1" || body["ts"] != float64(1704067200000) {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["v"]; ok {
		t.Errorf("REST body must not carry a version: %v", body)
	}

	file := t.TempDir() + "/data.json"
	writeFile(t, file, `{"from":"file"}`)
	before := time.Now().UnixMilli()
	if _, err := runCmd(t, NewEventsCmd(), "send", "user.signup", "--data-file", file); err != nil {
		t.Fatal(err)
	}
	body = decodeBody(t, rec.last(t).Body)
	ts, _ := body["ts"].(float64)
	if eventsData(t, body)["from"] != "file" || int64(ts) < before || int64(ts) > time.Now().UnixMilli() {
		t.Errorf("file body = %v (ts should default to now)", body)
	}
}

func TestEventsSend_EventAPI(t *testing.T) {
	apiSrv, apiRec := newMockServer(t, nil)
	setupCloudState(t, apiSrv.URL)
	evRec, seed := eventsUseEventAPI(t, jsonOK(eventsSentAPI))

	setStdin(t, `{"a":1}`)
	got, err := runCmd(t, NewEventsCmd(), "send", "app/thing", "--data-file", "-", "--event-version", "2024-01-01",
		"--ts", "1700000000000", "--id", "e-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	eventsRequireSent(t, got, "app/thing", "01EVT1")

	req := evRec.last(t)
	if req.Method != http.MethodPost || req.Path != "/e/"+eventsKey {
		t.Errorf("request = %s %s, want POST /e/%s", req.Method, req.Path, eventsKey)
	}
	if req.Auth != "" {
		t.Errorf("the Event API must not get an Authorization header, got %q", req.Auth)
	}
	body := decodeBody(t, req.Body)
	if body["name"] != "app/thing" || eventsData(t, body)["a"] != float64(1) || body["ts"] != float64(1700000000000) ||
		body["v"] != "2024-01-01" || body["id"] != "e-1" {
		t.Errorf("body = %v", body)
	}
	if s := seed(); !eventsSeedPattern.MatchString(s) {
		t.Errorf("x-inngest-event-id-seed = %q", s)
	}
	if n := len(apiRec.all()); n != 0 {
		t.Errorf("the REST API must not be used with an event key, got %d requests", n)
	}
}

func TestEventsSend_DevMode(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /e/test": jsonOK(`{"ids":["dev-1"],"status":200}`)})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "send", "dev/thing", "-d", `{"k":"v"}`, "--event-version", "1")
	if err != nil {
		t.Fatal(err)
	}
	eventsRequireSent(t, got, "dev/thing", "dev-1")
	req := rec.last(t)
	if req.Path != "/e/test" || req.Auth != "" {
		t.Errorf("dev send = %s (auth %q), want /e/test without auth", req.Path, req.Auth)
	}
	if body := decodeBody(t, req.Body); eventsData(t, body)["k"] != "v" || body["v"] != "1" {
		t.Errorf("body = %v", body)
	}
}

func TestEventsSend_StdinOnlyWithDataFileDash(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/events": jsonOK(eventsSentREST)})
	setupCloudState(t, srv.URL)
	setStdin(t, `{"leaked":true}`)

	if _, err := runCmd(t, NewEventsCmd(), "send", "x"); err != nil {
		t.Fatal(err)
	}
	if data := eventsData(t, decodeBody(t, rec.last(t).Body)); len(data) != 0 {
		t.Errorf("stdin must not be read implicitly; data = %v", data)
	}

	if _, err := runCmd(t, NewEventsCmd(), "send", "x", "--data-file", "-"); err != nil {
		t.Fatal(err)
	}
	if data := eventsData(t, decodeBody(t, rec.last(t).Body)); data["leaked"] != true {
		t.Errorf("--data-file - should read stdin; data = %v", data)
	}
}

func TestEventsSend_InputValidation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	dir := t.TempDir()
	file := dir + "/data.json"
	writeFile(t, file, `{"a":1}`)
	arrayFile := dir + "/array.json"
	writeFile(t, arrayFile, `[{"a":1}]`)

	for _, args := range [][]string{
		{"--data", `[1,2]`},
		{"--data", `"scalar"`},
		{"--data", `42`},
		{"--data", `not-json`},
		{"--data-file", arrayFile},
		{"--data", `{}`, "--data-file", file},
		{"--ts", "yesterday"},
		{"--ts", "2024-01-01"},
	} {
		_, err := runCmd(t, NewEventsCmd(), append([]string{"send", "x"}, args...)...)
		if exitCode(err) != clierr.ExitUsage {
			t.Errorf("%v: err = %v, want a usage error", args, err)
		}
	}

	_, err := runCmd(t, NewEventsCmd(), "send", "x", "--data", "[]")
	requireErrContains(t, err, "must be a JSON object")
	_, err = runCmd(t, NewEventsCmd(), "send", "x", "--data-file", dir+"/missing.json")
	requireErrContains(t, err, "reading")
	setStdinClosed(t)
	_, err = runCmd(t, NewEventsCmd(), "send", "x", "--data-file", "-")
	requireErrContains(t, err, "reading stdin")
	if _, err := runCmd(t, NewEventsCmd(), "send"); err == nil {
		t.Error("send without an event name must fail")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid input must not send anything, got %d requests", n)
	}
}

func TestEventsSend_VersionRequiresEventAPI(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEventsCmd(), "send", "x", "--event-version", "1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "needs the Event API")
	if n := len(rec.all()); n != 0 {
		t.Errorf("unsupported event version must not send a request, got %d", n)
	}
}

func TestEventsSend_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/events": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEventsCmd(), "send", "x")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "sending event")

	eventsUseEventAPI(t, jsonStatus(http.StatusBadRequest, `{"error":"event name is invalid","status":400}`))
	_, err = runCmd(t, NewEventsCmd(), "send", "x")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "event name is invalid")

	eventsUseEventAPI(t, jsonStatus(http.StatusUnauthorized, `{"error":"event key not found","status":401}`))
	_, err = runCmd(t, NewEventsCmd(), "send", "x")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "event key not found")
}

func TestEventsSendBatch_EventAPI(t *testing.T) {
	apiSrv, apiRec := newMockServer(t, nil)
	setupCloudState(t, apiSrv.URL)
	evRec, seed := eventsUseEventAPI(t, jsonOK(`{"ids":["e1","e2"],"status":200}`))

	file := t.TempDir() + "/batch.json"
	writeFile(t, file, `[{"name":"a"},{"name":"b","data":{"x":1}}]`)
	got, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", file)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	obj := decodeObject(t, got)
	if len(obj) != 2 || obj["count"] != float64(2) || fmt.Sprint(obj["ids"]) != "[e1 e2]" {
		t.Errorf("result = %v", obj)
	}

	req := evRec.last(t)
	var sent []map[string]any
	if err := json.Unmarshal([]byte(req.Body), &sent); err != nil || len(sent) != 2 || sent[1]["name"] != "b" {
		t.Errorf("batch body = %s (%v), want a JSON array of 2 events", req.Body, err)
	}
	if req.Path != "/e/"+eventsKey || req.Auth != "" || !eventsSeedPattern.MatchString(seed()) {
		t.Errorf("request = %s auth=%q seed=%q", req.Path, req.Auth, seed())
	}
	if n := len(apiRec.all()); n != 0 {
		t.Errorf("batches must go to the Event API only, got %d REST requests", n)
	}

	setStdin(t, `[{"name":"c"}]`)
	got, err = runCmd(t, NewEventsCmd(), "send-batch", "--file", "-")
	if err != nil || decodeObject(t, got)["count"] != float64(1) {
		t.Fatalf("stdin batch: %v %s", err, got)
	}
	if body := evRec.last(t).Body; body != `[{"name":"c"}]` {
		t.Errorf("stdin batch body = %s", body)
	}
}

func TestEventsSendBatch_DevMode(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /e/test": jsonOK(`{"ids":["d1"],"status":200}`)})
	setupDevState(t, srv.URL)

	file := t.TempDir() + "/batch.json"
	writeFile(t, file, `[{"name":"dev/a"}]`)
	got, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", file)
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["count"] != float64(1) || fmt.Sprint(obj["ids"]) != "[d1]" {
		t.Errorf("result = %v", obj)
	}
	if req := rec.last(t); req.Path != "/e/test" || req.Auth != "" || req.Body != `[{"name":"dev/a"}]` {
		t.Errorf("dev batch = %s auth=%q body=%s", req.Path, req.Auth, req.Body)
	}
}

func TestEventsSendBatch_Validation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	t.Setenv("INNGEST_EVENT_KEY", eventsKey)
	dir := t.TempDir()

	tooMany := "[" + strings.Repeat(`{"name":"a"},`, inngest.MaxBatchEvents) + `{"name":"a"}]`
	for name, tc := range map[string]struct{ content, msg string }{
		"object":     {`{"name":"a"}`, "JSON array"},
		"invalid":    {`[`, "JSON array"},
		"empty":      {`[]`, "got 0"},
		"too-many":   {tooMany, fmt.Sprintf("got %d", inngest.MaxBatchEvents+1)},
		"no-name":    {`[{"name":"a"},{"data":{}}]`, "event 1"},
		"not-object": {`[1]`, "event 0"},
	} {
		path := dir + "/" + name + ".json"
		writeFile(t, path, tc.content)
		_, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", path)
		if exitCode(err) != clierr.ExitUsage || !strings.Contains(fmt.Sprint(err), tc.msg) {
			t.Errorf("%s: err = %v, want a usage error mentioning %q", name, err, tc.msg)
		}
	}

	_, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", dir+"/missing.json")
	requireErrContains(t, err, "reading")
	_, err = runCmd(t, NewEventsCmd(), "send-batch")
	requireErrContains(t, err, "file")
	if _, err := runCmd(t, NewEventsCmd(), "send-batch", "extra", "--file", dir+"/object.json"); err == nil {
		t.Error("send-batch takes no arguments")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid batches must not be sent, got %d requests", n)
	}
}

func TestEventsSendBatch_MarshalledSizeLimit(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	t.Setenv("INNGEST_EVENT_KEY", eventsKey)

	const prefix, suffix = `[{"name":"<`, `"}]`
	// The input fits, but JSON marshaling escapes '<' and exceeds the limit.
	file := t.TempDir() + "/batch.json"
	writeFile(t, file, prefix+strings.Repeat("x", inngest.MaxBatchBytes-len(prefix)-len(suffix))+suffix)
	_, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", file)
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, fmt.Sprintf("the Event API accepts at most %d", inngest.MaxBatchBytes))
	if n := len(rec.all()); n != 0 {
		t.Errorf("oversized batch must not send a request, got %d", n)
	}
}

func TestEventsSendBatch_Errors(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	file := t.TempDir() + "/batch.json"
	writeFile(t, file, `[{"name":"a"}]`)

	_, err := runCmd(t, NewEventsCmd(), "send-batch", "--file", file)
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "sending events")
	requireErrContains(t, err, "needs an event key")
	if n := len(rec.all()); n != 0 {
		t.Errorf("a batch without an event key must not be sent, got %d requests", n)
	}

	eventsUseEventAPI(t, jsonStatus(http.StatusUnauthorized, `{"error":"event key not found","status":401}`))
	_, err = runCmd(t, NewEventsCmd(), "send-batch", "--file", file)
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "event key not found")
}

func TestEventsGet(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/events/01EVT1":      jsonOK(`{"data":` + eventsV2EventJSON + `}`),
		"/v2/events/01EVT1/runs": jsonOK(eventsRunsPage),
		"/v2/events/quiet":       jsonOK(`{"data":{"id":"quiet","name":"noop"}}`),
		"/v2/events/quiet/runs":  jsonOK(`{"data":[],"page":{"hasMore":false}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "get", "01EVT1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	obj := decodeObject(t, got)
	event, _ := obj["event"].(map[string]any)
	runs, _ := obj["runs"].([]any)
	if len(obj) != 2 || event == nil || len(runs) != 1 {
		t.Fatalf("result = %v, want {event, runs}", obj)
	}
	if event["id"] != "01EVT1" || event["idempotencyKey"] != "idem-1" || event["receivedAt"] == nil || event["payload"] == nil {
		t.Errorf("event = %v", event)
	}
	if run, _ := runs[0].(map[string]any); run["id"] != "01RUN1" || run["functionId"] != "fn-1" || run["appId"] != "app-1" || run["output"] == nil {
		t.Errorf("run = %v", runs[0])
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	for _, r := range reqs {
		if r.Auth == "" {
			t.Errorf("%s must be authenticated", r.Path)
		}
		switch r.Path {
		case "/v2/events/01EVT1":
			if fmt.Sprint(r.Query["include"]) != "[payload]" {
				t.Errorf("event include = %v", r.Query["include"])
			}
		case "/v2/events/01EVT1/runs":
			if fmt.Sprint(r.Query["include"]) != "[output]" || fmt.Sprint(r.Query["limit"]) != "[40]" {
				t.Errorf("runs query = %v", r.Query)
			}
		default:
			t.Errorf("unexpected request %s", r.Path)
		}
	}

	got, err = runCmd(t, NewEventsCmd(), "get", "quiet")
	if err != nil || !strings.Contains(got, `"runs": []`) {
		t.Errorf("an event without runs should print runs: [] (%v):\n%s", err, got)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewEventsCmd(), "get", "01EVT1")
	if err != nil || !strings.Contains(got, "event: ") || !strings.Contains(got, "runs: ") || !strings.Contains(got, "01EVT1") {
		t.Errorf("text output (%v):\n%s", err, got)
	}
}

func TestEventsGet_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/events/missing":    jsonStatus(http.StatusNotFound, v2NotFound),
		"/v2/events/denied":     jsonStatus(http.StatusForbidden, v2Unauthorized),
		"/v2/events/norun":      jsonOK(`{"data":{"id":"norun","name":"x"}}`),
		"/v2/events/norun/runs": jsonStatus(http.StatusBadRequest, v2BadRequest),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEventsCmd(), "get", "missing")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting event")
	_, err = runCmd(t, NewEventsCmd(), "get", "denied")
	requireExit(t, err, clierr.ExitAuth)

	got, err := runCmd(t, NewEventsCmd(), "get", "norun")
	requireErrContains(t, err, "getting event runs")
	if got != "" {
		t.Errorf("nothing should be printed on error, got %q", got)
	}
	if _, err := runCmd(t, NewEventsCmd(), "get"); err == nil {
		t.Error("get without an ID must fail")
	}
}

func TestEventsList_QueryAndEnvelope(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/events": jsonOK(eventsListPage)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "list", "--name", "user.signup, user.login,", "--since", "2h",
		"--until", "2099-06-01T00:00:00Z", "--after", "c1", "--limit", "50")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := rec.last(t)
	q := req.Query
	if req.Method != http.MethodGet || req.Path != "/v2/events" || req.Auth == "" {
		t.Errorf("request = %s %s auth=%q", req.Method, req.Path, req.Auth)
	}
	if fmt.Sprint(q["name"]) != "[user.signup user.login]" || fmt.Sprint(q["until"]) != "[2099-06-01T00:00:00Z]" ||
		fmt.Sprint(q["cursor"]) != "[c1]" || fmt.Sprint(q["limit"]) != "[50]" || len(q["from"]) != 1 || len(q["include"]) != 0 {
		t.Errorf("query = %v", q)
	}
	if from, err := time.Parse(time.RFC3339Nano, q["from"][0]); err != nil || time.Since(from) < 2*time.Hour-time.Minute || time.Since(from) > 2*time.Hour+time.Minute {
		t.Errorf("from = %v (%v), want about 2h ago", q["from"], err)
	}

	items, page := decodeList(t, got)
	if len(items) != 2 || page["cursor"] != "ev-next" || page["hasMore"] != true {
		t.Fatalf("items = %v page = %v", items, page)
	}
	for _, key := range []string{"id", "name", "receivedAt", "occurredAt", "idempotencyKey", "version", "source", "payload"} {
		if items[0][key] == nil {
			t.Errorf("item missing camelCase key %q: %v", key, items[0])
		}
	}
	if _, ok := items[1]["receivedAt"]; ok {
		t.Errorf("unset timestamps should be omitted: %v", items[1])
	}
}

func TestEventsList_PayloadDefaults(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/events": jsonOK(`{"data":[],"page":{"hasMore":false}}`)})
	setupCloudState(t, srv.URL)

	for _, tc := range []struct {
		args           []string
		limit, include string
	}{
		{nil, "[20]", "[]"},
		{[]string{"--payload"}, "[5]", "[payload]"},
		{[]string{"--payload", "--limit", "3"}, "[3]", "[payload]"},
	} {
		got, err := runCmd(t, NewEventsCmd(), append([]string{"list"}, tc.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		q := rec.last(t).Query
		if fmt.Sprint(q["limit"]) != tc.limit || fmt.Sprint(q["include"]) != tc.include {
			t.Errorf("%v: query = %v", tc.args, q)
		}
		if items, page := decodeList(t, got); len(items) != 0 || page["hasMore"] != false {
			t.Errorf("%v: items=%v page=%v", tc.args, items, page)
		}
	}
	if q := rec.last(t).Query; len(q["from"])+len(q["until"])+len(q["cursor"])+len(q["name"]) != 0 {
		t.Errorf("unset filters must not be sent: %v", q)
	}
}

func TestEventsList_Validation(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"--limit=-1"}, "between 1 and 50"},
		{[]string{"--limit", "51"}, "between 1 and 50"},
		{[]string{"--payload", "--limit", "6"}, "between 1 and 5 with --payload"},
		{[]string{"--name", strings.TrimSuffix(strings.Repeat("n,", inngest.MaxEventNames+1), ",")}, "at most 20"},
		{[]string{"--since", "bogus"}, "--since"},
		{[]string{"--until", "bogus"}, "--until"},
		{[]string{"--since", "1h", "--until", "2h"}, "before --until"},
	} {
		_, err := runCmd(t, NewEventsCmd(), append([]string{"list"}, tc.args...)...)
		if exitCode(err) != clierr.ExitUsage || !strings.Contains(fmt.Sprint(err), tc.msg) {
			t.Errorf("%v: err = %v, want a usage error mentioning %q", tc.args, err, tc.msg)
		}
	}
	if _, err := runCmd(t, NewEventsCmd(), "list", "extra"); err == nil {
		t.Error("list takes no arguments")
	}
}

func TestEventsList_All(t *testing.T) {
	var calls atomic.Int32
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/events": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				jsonOK(eventsListPage)(w, r)
				return
			}
			if r.URL.Query().Get("cursor") != "ev-next" {
				t.Errorf("second page cursor = %q", r.URL.Query().Get("cursor"))
			}
			jsonOK(eventsLastPage)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "list", "--all", "--name", "user.signup")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 3 || items[2]["id"] != "01EVT3" || page["hasMore"] != false || calls.Load() != 2 {
		t.Errorf("items=%d page=%v calls=%d", len(items), page, calls.Load())
	}
	if _, ok := page["cursor"]; ok {
		t.Errorf("--all must not print a cursor: %v", page)
	}
	for _, r := range rec.all() {
		if fmt.Sprint(r.Query["name"]) != "[user.signup]" || fmt.Sprint(r.Query["limit"]) != "[20]" {
			t.Errorf("every page must keep the filters: %v", r.Query)
		}
	}
}

func TestEventsList_AllStopsAtMaxPages(t *testing.T) {
	var calls atomic.Int32
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/events": func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			jsonOK(eventsListPage)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewEventsCmd(), "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2*maxPages || calls.Load() != maxPages || page["hasMore"] != true || page["cursor"] == nil {
		t.Errorf("items=%d calls=%d page=%v; a truncated --all must keep the cursor", len(items), calls.Load(), page)
	}
	if !strings.Contains(stderr, "stopped after") {
		t.Errorf("stderr = %q, want a truncation warning", stderr)
	}
}

func TestEventsList_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/events": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewEventsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing events")

	var calls atomic.Int32
	srv2, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/events": func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				jsonOK(eventsListPage)(w, r)
				return
			}
			jsonStatus(http.StatusBadRequest, v2BadRequest)(w, r)
		},
	})
	state.APIBaseURL = srv2.URL
	got, err := runCmd(t, NewEventsCmd(), "list", "--all")
	requireErrContains(t, err, "listing events")
	if got != "" || calls.Load() != 2 {
		t.Errorf("a failed page must abort --all: calls=%d output=%q", calls.Load(), got)
	}
}

func TestEventsList_TableAndText(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/events": jsonOK(eventsListPage)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, stderr, err := runCmdStderr(t, NewEventsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	received := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	for _, want := range []string{"ID", "NAME", "RECEIVED", "01EVT1", "user.signup", received, "01EVT2", "user.login"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "IDEMPOTENCY") {
		t.Errorf("table should use the event rows, not raw items:\n%s", got)
	}
	if !strings.Contains(stderr, "--after ev-next") {
		t.Errorf("expected a next-page hint on stderr, got %q", stderr)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewEventsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"id: 01EVT1", "name: user.signup", "idempotencyKey: idem-1", "id: 01EVT2"} {
		if !strings.Contains(got, want) {
			t.Errorf("text missing %q:\n%s", want, got)
		}
	}
}

func TestEventsRows(t *testing.T) {
	at := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	rows := eventRows([]inngest.Event{{ID: "a", Name: "n", ReceivedAt: &at}, {ID: "b"}})
	if len(rows) != 2 || rows[0].Received != at.Local().Format("2006-01-02 15:04:05") || rows[1].Received != "" || rows[1].ID != "b" {
		t.Errorf("rows = %+v", rows)
	}
	if rows := eventRows(nil); len(rows) != 0 {
		t.Errorf("nil rows = %+v", rows)
	}
}

func TestEventsTypes(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/insights/events/schemas": jsonOK(`{"data":[{"name":"app/a","schema":{"type":"object"}},{"name":"app/b"}],"page":{"hasMore":false}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "types")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Data []string       `json:"data"`
		Page map[string]any `json:"page"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil || fmt.Sprint(env.Data) != "[app/a app/b]" || env.Page["hasMore"] != false {
		t.Errorf("types = %s (%v)", got, err)
	}
	if req := rec.last(t); req.Auth == "" || fmt.Sprint(req.Query["limit"]) != "[100]" {
		t.Errorf("request = %+v", req)
	}

	got, err = runCmd(t, NewEventsCmd(), "types", "--schema")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 2 || items[0]["name"] != "app/a" || items[0]["schema"] == nil || items[1]["schema"] != nil {
		t.Errorf("schemas = %v", items)
	}

	state.Output = testOutputTable
	got, err = runCmd(t, NewEventsCmd(), "types")
	if err != nil || got != "app/a\napp/b\n" {
		t.Errorf("table types = %q (%v)", got, err)
	}
}

func TestEventsTypes_DevMode(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/api/v2/events": jsonOK(`{"data":[{"id":"1","name":"z/e"},{"id":"2","name":"a/e"},{"id":"3","name":"z/e"}],"page":{"hasMore":false}}`),
	})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewEventsCmd(), "types")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Data []string `json:"data"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil || fmt.Sprint(env.Data) != "[a/e z/e]" {
		t.Errorf("dev types = %s (%v)", got, err)
	}
	req := rec.last(t)
	if req.Auth != "" || fmt.Sprint(req.Query["limit"]) != "[50]" || len(req.Query["from"]) != 1 {
		t.Errorf("dev request = %+v", req)
	}
}

func TestEventsTypes_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/insights/events/schemas": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewEventsCmd(), "types")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing event types")
	if _, err := runCmd(t, NewEventsCmd(), "types", "extra"); err == nil {
		t.Error("types takes no arguments")
	}
}
