package commands

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	sessionsKeysJSON = `{"data":[{"id":"conversationId","createdAt":"2024-01-01T00:00:00Z"},{"id":"userId"}],
		"page":{"cursor":"k2","hasMore":true,"limit":5}}`
	sessionsGroupsJSON = `{"data":[{"id":"conv-1","runCount":4,"failedRunCount":1,"failureRate":0.25,
		"lastActiveAt":"2024-01-01T00:00:00Z","functions":[{"id":"fn-1","name":"My Fn"}]}],"page":{"hasMore":false}}`
	sessionsRunsJSON = `{"data":[{"id":"01RUN1","status":"COMPLETED","function":{"id":"fn-1","slug":"app-1-fn-1"},
		"eventName":"chat.message","queuedAt":"2024-01-01T00:00:00Z","startedAt":"2024-01-01T00:00:01Z","endedAt":"2024-01-01T00:00:02Z"}],
		"page":{"cursor":"r2","hasMore":true}}`
	experimentsListJSON = `{"data":[{"id":"exp-1","function":{"id":"fn","app":{"id":"app-1"}},"selectionStrategy":"weighted","variants":["a","b"],
		"variantCount":2,"totalRuns":10,"firstSeen":"2024-01-01T00:00:00Z"}],"page":{"cursor":"e2","hasMore":true}}`
	experimentsDetailJSON = `{"data":{"id":"exp-1","selectionStrategy":"weighted",
		"variants":[{"variantName":"a","runCount":5,"metrics":[{"key":"latency","avg":1.5,"min":1,"max":2}]}],
		"variantWeights":[{"variantName":"a","weight":0.5}],"lastSeen":"2024-01-02T00:00:00Z"}}`
	sessionsSince = "2024-01-01T00:00:00Z"
	sessionsUntil = "2024-01-02T00:00:00Z"
)

// sessionsEscapedPaths records the raw (escaped) path of each request.
type sessionsEscapedPaths struct {
	mu    sync.Mutex
	paths []string
}

func (p *sessionsEscapedPaths) handler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.paths = append(p.paths, r.URL.EscapedPath())
		p.mu.Unlock()
		jsonOK(body)(w, r)
	}
}

func (p *sessionsEscapedPaths) last(t *testing.T) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.paths) == 0 {
		t.Fatal("no requests were made")
	}
	return p.paths[len(p.paths)-1]
}

// sessionsQuery returns the single value of key in q, failing when there is
// not exactly one.
func sessionsQuery(t *testing.T, q map[string][]string, key string) string {
	t.Helper()
	if len(q[key]) != 1 {
		t.Fatalf("query %s = %v, want one value (query %v)", key, q[key], q)
	}
	return q[key][0]
}

func TestSessionsCmdHasSubcommands(t *testing.T) {
	cmd := NewSessionsCmd()
	for _, name := range []string{"keys", "list", "runs"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewSessionsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestSessionsKeys(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/sessions": jsonOK(sessionsKeysJSON)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewSessionsCmd(), "keys", "--search", "conv", "--limit", "5", "--after", "c1")
	if err != nil {
		t.Fatal(err)
	}
	q := rec.last(t).Query
	if sessionsQuery(t, q, "search") != "conv" || sessionsQuery(t, q, "limit") != "5" || sessionsQuery(t, q, "cursor") != "c1" {
		t.Errorf("query = %v", q)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || items[0]["id"] != "conversationId" || items[0]["createdAt"] != "2024-01-01T00:00:00Z" {
		t.Errorf("items = %v", items)
	}
	if _, ok := items[1]["createdAt"]; ok {
		t.Errorf("unset createdAt must be omitted: %v", items[1])
	}
	if page["cursor"] != "k2" || page["hasMore"] != true || len(page) != 2 {
		t.Errorf("page = %v", page)
	}

	// Defaults: limit 20, no search, no cursor.
	if _, err := runCmd(t, NewSessionsCmd(), "keys"); err != nil {
		t.Fatal(err)
	}
	q = rec.last(t).Query
	if sessionsQuery(t, q, "limit") != "20" || q["search"] != nil || q["cursor"] != nil {
		t.Errorf("default query = %v", q)
	}
}

func TestSessionsKeys_TableAndFields(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/sessions": jsonOK(sessionsKeysJSON)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, stderr, err := runCmdStderr(t, NewSessionsCmd(), "keys")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ID", "CREATED_AT", "conversationId", "userId"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(stderr, "--after k2") {
		t.Errorf("expected a next-page hint, got %q", stderr)
	}

	state.Output = testOutputJSON
	output.SetFields([]string{"id"})
	got, err = runCmd(t, NewSessionsCmd(), "keys")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 2 || len(items[0]) != 1 || items[0]["id"] != "conversationId" {
		t.Errorf("--fields id items = %v", items)
	}
}

func TestSessionsKeys_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/sessions": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	for _, limit := range []string{"0", "101", "-1"} {
		_, err := runCmd(t, NewSessionsCmd(), "keys", "--limit", limit)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "--limit must be between 1 and 100")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid --limit must not reach the API, got %d requests", n)
	}

	_, err := runCmd(t, NewSessionsCmd(), "keys", "--limit", "100")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing session keys")

	if _, err := runCmd(t, NewSessionsCmd(), "keys", "extra"); err == nil {
		t.Error("keys takes no arguments")
	}
}

func TestSessionsList(t *testing.T) {
	var paths sessionsEscapedPaths
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/sessions/*": paths.handler(sessionsGroupsJSON)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewSessionsCmd(), "list", "conversationId", "--search", "conv", "--limit", "1",
		"--after", "c1", "--since", sessionsSince, "--until", sessionsUntil)
	if err != nil {
		t.Fatal(err)
	}
	r := rec.last(t)
	if r.Path != "/v2/sessions/conversationId" {
		t.Errorf("path = %s", r.Path)
	}
	checks := map[string]string{"search": "conv", "limit": "1", "cursor": "c1", "from": sessionsSince, "until": sessionsUntil}
	for k, want := range checks {
		if got := sessionsQuery(t, r.Query, k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "conv-1" || items[0]["runCount"] != float64(4) ||
		items[0]["failureRate"] != 0.25 || items[0]["functions"] == nil {
		t.Errorf("items = %v", items)
	}
	if page["hasMore"] != false || page["cursor"] != nil {
		t.Errorf("page = %v", page)
	}

	// The key is one escaped path segment; only --until bounds the range.
	if _, err := runCmd(t, NewSessionsCmd(), "list", "user/id x", "--until", "1h"); err != nil {
		t.Fatal(err)
	}
	if p := paths.last(t); p != "/v2/sessions/user%2Fid%20x" {
		t.Errorf("escaped path = %s", p)
	}
	q := rec.last(t).Query
	if q["from"] != nil || len(q["until"]) != 1 || q["search"] != nil {
		t.Errorf("query = %v", q)
	}
}

func TestSessionsList_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/sessions/missing": jsonStatus(http.StatusNotFound, v2NotFound)})
	setupCloudState(t, srv.URL)

	for _, args := range []string{
		"--limit 0", "--limit 101", "--since bogus", "--until bogus", "--since 1h --until 2h",
		"--since " + sessionsUntil + " --until " + sessionsSince,
	} {
		_, err := runCmd(t, NewSessionsCmd(), append([]string{"list", "k"}, strings.Fields(args)...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid flags must not reach the API, got %d requests", n)
	}

	_, err := runCmd(t, NewSessionsCmd(), "list", "missing")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "listing sessions")

	if _, err := runCmd(t, NewSessionsCmd(), "list"); err == nil {
		t.Error("list needs a session key")
	}
}

func TestSessionsRuns(t *testing.T) {
	var paths sessionsEscapedPaths
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/sessions/*": paths.handler(sessionsRunsJSON)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewSessionsCmd(), "runs", "conversationId", "a/b c", "--limit", "2", "--after", "c1",
		"--since", sessionsSince, "--until", sessionsUntil)
	if err != nil {
		t.Fatal(err)
	}
	r := rec.last(t)
	if r.Path != "/v2/sessions/conversationId/a/b c/runs" {
		t.Errorf("decoded path = %q", r.Path)
	}
	if p := paths.last(t); p != "/v2/sessions/conversationId/a/b%20c/runs" {
		t.Errorf("escaped path = %s", p)
	}
	checks := map[string]string{"limit": "2", "cursor": "c1", "from": sessionsSince, "until": sessionsUntil}
	for k, want := range checks {
		if got := sessionsQuery(t, r.Query, k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "01RUN1" || items[0]["eventName"] != "chat.message" || items[0]["status"] != "COMPLETED" {
		t.Errorf("items = %v", items)
	}
	if fn, _ := items[0]["function"].(map[string]any); fn["slug"] != "app-1-fn-1" {
		t.Errorf("function = %v", items[0]["function"])
	}
	if page["cursor"] != "r2" || page["hasMore"] != true {
		t.Errorf("page = %v", page)
	}

	// A slash in the key is escaped (it is a single segment); one in the ID is not.
	if _, err := runCmd(t, NewSessionsCmd(), "runs", "k/1", "id/2"); err != nil {
		t.Fatal(err)
	}
	if p := paths.last(t); p != "/v2/sessions/k%2F1/id/2/runs" {
		t.Errorf("escaped path = %s", p)
	}
	q := rec.last(t).Query
	if sessionsQuery(t, q, "limit") != "20" || q["from"] != nil || q["until"] != nil || q["cursor"] != nil {
		t.Errorf("default query = %v", q)
	}
}

func TestSessionsRuns_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/sessions/k/s1/runs": jsonStatus(http.StatusForbidden, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	for _, args := range []string{"--limit 0", "--limit 101", "--since bogus", "--until bogus", "--since 1h --until 2h"} {
		_, err := runCmd(t, NewSessionsCmd(), append([]string{"runs", "k", "s1"}, strings.Fields(args)...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid flags must not reach the API, got %d requests", n)
	}

	_, err := runCmd(t, NewSessionsCmd(), "runs", "k", "s1")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing session runs")

	if _, err := runCmd(t, NewSessionsCmd(), "runs", "k"); err == nil {
		t.Error("runs needs a key and a session ID")
	}
}

func TestExperimentsCmdHasSubcommands(t *testing.T) {
	cmd := NewExperimentsCmd()
	for _, name := range []string{"list", "get"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewExperimentsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestExperimentsList_Function(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn/experiments":       jsonOK(experimentsListJSON),
		"GET /v2/apps/app-1/functions/app-1-fn/experiments": jsonOK(experimentsListJSON),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewExperimentsCmd(), "list", "--app", testAppID, "--function", "app-1-fn",
		"--since", sessionsSince, "--until", sessionsUntil, "--limit", "3", "--after", "c1")
	if err != nil {
		t.Fatal(err)
	}
	r := rec.last(t)
	if r.Path != "/v2/apps/app-1/functions/app-1-fn/experiments" {
		t.Errorf("path = %s", r.Path)
	}
	checks := map[string]string{"limit": "3", "cursor": "c1", "from": sessionsSince, "until": sessionsUntil}
	for k, want := range checks {
		if got := sessionsQuery(t, r.Query, k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
	if r.Query["appId"] != nil {
		t.Errorf("the app is in the path, not the query: %v", r.Query)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "exp-1" || items[0]["variantCount"] != float64(2) || items[0]["totalRuns"] != float64(10) {
		t.Errorf("items = %v", items)
	}
	if page["cursor"] != "e2" || page["hasMore"] != true {
		t.Errorf("page = %v", page)
	}

	// An unprefixed function ID is used as is.
	if _, err := runCmd(t, NewExperimentsCmd(), "list", "--app", testAppID, "--function", "fn"); err != nil {
		t.Fatal(err)
	}
	if p := rec.last(t).Path; p != "/v2/apps/app-1/functions/fn/experiments" {
		t.Errorf("path = %s", p)
	}
}

func TestExperimentsList_AppAndAll(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/experiments": jsonOK(experimentsListJSON)})
	setupCloudState(t, srv.URL)

	if _, err := runCmd(t, NewExperimentsCmd(), "list", "--app", testAppID); err != nil {
		t.Fatal(err)
	}
	if q := rec.last(t).Query; sessionsQuery(t, q, "appId") != testAppID || sessionsQuery(t, q, "limit") != "20" {
		t.Errorf("query = %v", q)
	}

	got, err := runCmd(t, NewExperimentsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	if q := rec.last(t).Query; q["appId"] != nil || q["from"] != nil || q["until"] != nil {
		t.Errorf("query = %v", q)
	}
	items, _ := decodeList(t, got)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	fn, _ := items[0]["function"].(map[string]any)
	app, _ := fn["app"].(map[string]any)
	if app["id"] != testAppID {
		t.Errorf("function.app.id = %v, want %q", app["id"], testAppID)
	}
}

func TestExperimentsList_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/experiments": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewExperimentsCmd(), "list", "--function", "fn")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--function needs --app")

	for _, args := range []string{"--limit 0", "--limit 101", "--since bogus", "--until bogus", "--since 1h --until 2h"} {
		_, err := runCmd(t, NewExperimentsCmd(), append([]string{"list"}, strings.Fields(args)...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid flags must not reach the API, got %d requests", n)
	}

	_, err = runCmd(t, NewExperimentsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing experiments")

	if _, err := runCmd(t, NewExperimentsCmd(), "list", "extra"); err == nil {
		t.Error("list takes no arguments")
	}
}

func TestExperimentsGet(t *testing.T) {
	var paths sessionsEscapedPaths
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/apps/app-1/functions/fn/experiments/*":       paths.handler(experimentsDetailJSON),
		"GET /v2/apps/app-1/functions/app-1-fn/experiments/*": paths.handler(experimentsDetailJSON),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewExperimentsCmd(), "get", "exp-1", "--app", testAppID, "--function", "app-1-fn",
		"--variant", "a", "--since", sessionsSince, "--until", sessionsUntil)
	if err != nil {
		t.Fatal(err)
	}
	r := rec.last(t)
	if r.Path != "/v2/apps/app-1/functions/app-1-fn/experiments/exp-1" {
		t.Errorf("path = %s", r.Path)
	}
	checks := map[string]string{"variant": "a", "from": sessionsSince, "until": sessionsUntil}
	for k, want := range checks {
		if got := sessionsQuery(t, r.Query, k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
	obj := decodeObject(t, got)
	if obj["id"] != "exp-1" || obj["selectionStrategy"] != "weighted" || obj["lastSeen"] != "2024-01-02T00:00:00Z" {
		t.Errorf("detail = %v", obj)
	}
	variants, _ := obj["variants"].([]any)
	if len(variants) != 1 {
		t.Fatalf("variants = %v", obj["variants"])
	}
	if v, _ := variants[0].(map[string]any); v["variantName"] != "a" || v["runCount"] != float64(5) || v["metrics"] == nil {
		t.Errorf("variant = %v", variants[0])
	}
	if _, ok := obj["data"]; ok {
		t.Error("get prints the detail bare, not in an envelope")
	}

	// No variant or range: no query; the experiment ID is escaped per segment.
	if _, err := runCmd(t, NewExperimentsCmd(), "get", "exp/a b", "--app", testAppID, "--function", "fn"); err != nil {
		t.Fatal(err)
	}
	if q := rec.last(t).Query; len(q) != 0 {
		t.Errorf("query = %v", q)
	}
	if p := paths.last(t); p != "/v2/apps/app-1/functions/fn/experiments/exp/a%20b" {
		t.Errorf("escaped path = %s", p)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewExperimentsCmd(), "get", "exp-1", "--app", testAppID, "--function", "fn")
	if err != nil || !strings.Contains(got, "id: exp-1") || !strings.Contains(got, "selectionStrategy: weighted") {
		t.Errorf("text = %q (%v)", got, err)
	}
}

func TestExperimentsGet_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/apps/app-1/functions/fn/experiments/missing": jsonStatus(http.StatusNotFound, v2NotFound),
		"/v2/apps/app-1/functions/fn/experiments/denied":  jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)

	// Required flags: the root command maps these to exit 3 (wrapUsageErrors).
	for flag, args := range map[string][]string{
		`"app"`:      {"get", "exp-1", "--function", "fn"},
		`"function"`: {"get", "exp-1", "--app", testAppID},
	} {
		_, err := runCmd(t, NewExperimentsCmd(), args...)
		requireErrContains(t, err, "required flag")
		requireErrContains(t, err, flag)
	}

	for _, args := range []string{"--since bogus", "--until bogus", "--since 1h --until 2h"} {
		full := append([]string{"get", "exp-1", "--app", testAppID, "--function", "fn"}, strings.Fields(args)...)
		_, err := runCmd(t, NewExperimentsCmd(), full...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid flags must not reach the API, got %d requests", n)
	}

	_, err := runCmd(t, NewExperimentsCmd(), "get", "missing", "--app", testAppID, "--function", "fn")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting experiment")

	_, err = runCmd(t, NewExperimentsCmd(), "get", "denied", "--app", testAppID, "--function", "fn")
	requireExit(t, err, clierr.ExitAuth)

	if _, err := runCmd(t, NewExperimentsCmd(), "get", "--app", testAppID, "--function", "fn"); err == nil {
		t.Error("get needs an experiment ID")
	}
}
