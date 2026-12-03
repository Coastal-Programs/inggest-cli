package commands

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	healthAccountOK   = `{"data":{"id":"acct-1","name":"Acme"}}`
	healthEventKey    = "evkey-health"
	healthScopeBody   = `{"errors":[{"code":"insufficient_scope","message":"missing account scope"}]}`
	healthForbidBody  = `{"errors":[{"code":"forbidden","message":"forbidden"}]}`
	metricsSinglePage = `{"data":[{"id":"r1","status":"QUEUED","app":{"id":"app-1"},"function":{"id":"fn-1","name":"My Fn"}}],"page":{"cursor":"more","hasMore":true}}`
)

// healthClosedURL returns the URL of a server that is no longer listening.
func healthClosedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

// healthStatuses maps each check name to its status.
func healthStatuses(t *testing.T, out string) (map[string]string, map[string]any) {
	t.Helper()
	obj := decodeObject(t, out)
	checks, ok := obj["checks"].([]any)
	if !ok {
		t.Fatalf("checks missing: %s", out)
	}
	got := map[string]string{}
	order := make([]string, 0, len(checks))
	for _, c := range checks {
		m := c.(map[string]any)
		got[m["check"].(string)] = m["status"].(string)
		order = append(order, m["check"].(string))
	}
	if strings.Join(order, ",") != "credential,event_key,api,dev_server" {
		t.Errorf("check order = %v", order)
	}
	return got, obj
}

func TestHealth_CloudAllOK(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonOK(healthAccountOK),
		"GET /dev":        jsonOK(`{}`),
	})
	setupCloudState(t, srv.URL)
	state.Config.EventKey = healthEventKey

	got, err := runCmd(t, NewHealthCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	statuses, obj := healthStatuses(t, got)
	want := map[string]string{"credential": "ok", "event_key": "ok", "api": "ok", "dev_server": "ok"}
	for k, v := range want {
		if statuses[k] != v {
			t.Errorf("%s = %q, want %q", k, statuses[k], v)
		}
	}
	if obj["healthy"] != true {
		t.Errorf("healthy = %v", obj["healthy"])
	}
	if !strings.Contains(got, "reachable, credential accepted") || !strings.Contains(got, "reachable at "+srv.URL) {
		t.Errorf("details missing:\n%s", got)
	}
	if rec.all()[0].Auth == "" {
		t.Error("account check must carry the credential")
	}
}

func TestHealth_CloudInsufficientScopeIsOK(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonStatus(http.StatusForbidden, healthScopeBody),
	})
	setupCloudState(t, srv.URL)
	state.DevServer = healthClosedURL(t)

	got, err := runCmd(t, NewHealthCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	statuses, obj := healthStatuses(t, got)
	if statuses["api"] != "ok" || statuses["event_key"] != "warn" || statuses["dev_server"] != "skip" || obj["healthy"] != true {
		t.Errorf("statuses = %v healthy = %v", statuses, obj["healthy"])
	}
	if !strings.Contains(got, "lacks the account scope") {
		t.Errorf("expected scope detail:\n%s", got)
	}
}

func TestHealth_CloudFailures(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"unauthorized": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
		"forbidden":    jsonStatus(http.StatusForbidden, healthForbidBody),
		"bad request":  jsonStatus(http.StatusBadRequest, v2BadRequest),
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account": handler})
			setupCloudState(t, srv.URL)
			state.DevServer = healthClosedURL(t)

			got, err := runCmd(t, NewHealthCmd())
			requireExit(t, err, clierr.ExitCheckFailed)
			requireErrContains(t, err, "health check failed")
			statuses, obj := healthStatuses(t, got)
			if statuses["api"] != "fail" || statuses["credential"] != "ok" || obj["healthy"] != false {
				t.Errorf("statuses = %v healthy = %v", statuses, obj["healthy"])
			}
		})
	}
}

func TestHealth_MissingCredential(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)
	state.Config = &config.Config{}
	state.DevServer = healthClosedURL(t)

	got, err := runCmd(t, NewHealthCmd())
	requireExit(t, err, clierr.ExitCheckFailed)
	statuses, _ := healthStatuses(t, got)
	if statuses["credential"] != "fail" || statuses["api"] != "fail" {
		t.Errorf("statuses = %v", statuses)
	}
	if !strings.Contains(got, "inngest auth login") {
		t.Errorf("credential detail should explain how to log in:\n%s", got)
	}
}

func TestHealth_DevMode(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /dev": jsonOK(`{}`)})
	setupDevState(t, srv.URL)

	got, err := runCmd(t, NewHealthCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	statuses, obj := healthStatuses(t, got)
	want := map[string]string{"credential": "skip", "event_key": "skip", "api": "skip", "dev_server": "ok"}
	for k, v := range want {
		if statuses[k] != v {
			t.Errorf("%s = %q, want %q", k, statuses[k], v)
		}
	}
	if obj["healthy"] != true {
		t.Errorf("healthy = %v", obj["healthy"])
	}
	for _, r := range rec.all() {
		if r.Path != "/dev" {
			t.Errorf("dev mode must not call the cloud API, got %s", r.Path)
		}
	}
}

func TestHealth_DevModeServerDown(t *testing.T) {
	setupDevState(t, healthClosedURL(t))

	got, err := runCmd(t, NewHealthCmd())
	requireExit(t, err, clierr.ExitCheckFailed)
	statuses, _ := healthStatuses(t, got)
	if statuses["dev_server"] != "fail" || !strings.Contains(got, "not reachable at "+state.DevServer) {
		t.Errorf("statuses = %v\n%s", statuses, got)
	}
}

func TestHealth_TextOutput(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonOK(healthAccountOK),
		"GET /dev":        jsonOK(`{}`),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, err := runCmd(t, NewHealthCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"✓  credential", "!  event_key", "✓  api", "✓  dev_server", "All checks passed."} {
		if !strings.Contains(got, want) {
			t.Errorf("text missing %q:\n%s", want, got)
		}
	}

	state.Output = testOutputTable
	state.Config = &config.Config{}
	state.DevServer = healthClosedURL(t)
	srv2, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	state.APIBaseURL = srv2.URL
	got, err = runCmd(t, NewHealthCmd())
	requireExit(t, err, clierr.ExitCheckFailed)
	for _, want := range []string{"✗  credential", "✗  api", "-  dev_server", "Some checks failed."} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
}

func TestHealth_FieldsUseStructuredOutput(t *testing.T) {
	setupDevState(t, healthClosedURL(t))
	state.Output = testOutputText
	output.SetFields([]string{"healthy"})

	got, err := runCmd(t, NewHealthCmd())
	requireExit(t, err, clierr.ExitCheckFailed)
	if strings.TrimSpace(got) != "healthy: false" {
		t.Errorf("--fields output = %q", got)
	}
}

func TestHealth_PrintError(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /dev": jsonOK(`{}`)})
	setupDevState(t, srv.URL)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	_ = w.Close()
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()

	cmd := NewHealthCmd()
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err = cmd.ExecuteContext(context.Background())
	os.Stdout = old
	if err == nil || exitCode(err) == clierr.ExitCheckFailed {
		t.Errorf("a write failure must be returned as-is, got %v", err)
	}
}

func TestHealth_RejectsArgs(t *testing.T) {
	setupDevState(t, healthClosedURL(t))
	if _, err := runCmd(t, NewHealthCmd(), "extra"); err == nil {
		t.Error("health takes no arguments")
	}
}

// metricsRun returns a v2 run JSON object with the given status and extra fields.
func metricsRun(id, status, extra string) string {
	s := `{"id":"` + id + `","status":"` + status + `","app":{"id":"app-1"},"function":{"id":"fn-1","name":"My Fn"}`
	if extra != "" {
		s += "," + extra
	}
	return s + "}"
}

// metricsRunsPage wraps runs in a v2 runs page.
func metricsRunsPage(cursor string, hasMore bool, runs ...string) string {
	more := "false"
	if hasMore {
		more = "true"
	}
	return `{"data":[` + strings.Join(runs, ",") + `],"page":{"cursor":"` + cursor + `","hasMore":` + more + `}}`
}

// metricsMixedRuns serves two pages of runs covering every status.
func metricsMixedRuns(t *testing.T) http.HandlerFunc {
	t.Helper()
	page1 := metricsRunsPage("c2", true,
		metricsRun("r1", "COMPLETED", `"durationMs":"1000"`),
		metricsRun("r2", "COMPLETED", `"durationMs":"3000"`),
		metricsRun("r3", "COMPLETED", `"startedAt":"2024-01-01T00:00:00Z","endedAt":"2024-01-01T00:00:02Z"`),
		metricsRun("r4", "COMPLETED", ""),
		metricsRun("r5", "FAILED", `"durationMs":"500"`),
	)
	page2 := metricsRunsPage("", false,
		metricsRun("r6", "CANCELLED", ""),
		metricsRun("r7", "QUEUED", ""),
		metricsRun("r8", "RUNNING", `"startedAt":"2024-01-01T00:00:00Z"`),
		metricsRun("r9", "PAUSED", ""),
		metricsRun("r10", "SKIPPED", ""),
		metricsRun("r11", "UNKNOWN", ""),
	)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "c2" {
			jsonOK(page2)(w, r)
			return
		}
		jsonOK(page1)(w, r)
	}
}

func TestMetrics_JSON(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": metricsMixedRuns(t)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewMetricsCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	m := decodeObject(t, got)
	want := map[string]any{
		"period": "24h", "total": 11.0, "queued": 1.0, "running": 1.0, "paused": 1.0, "completed": 4.0,
		"failed": 1.0, "cancelled": 1.0, "skipped": 1.0, "finished": 7.0, "successRate": 57.1, "failureRate": 14.3,
		"durationSamples": 4.0, "p50Ms": 1000.0, "p90Ms": 2000.0, "p99Ms": 2000.0, "truncated": false,
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v (%T), want %v", k, m[k], m[k], v)
		}
	}
	if len(m) != len(want) {
		t.Errorf("unexpected keys: %v", m)
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if reqs[1].Query["cursor"][0] != "c2" {
		t.Errorf("second page cursor = %v", reqs[1].Query["cursor"])
	}
	for _, r := range reqs {
		if r.Query["limit"][0] != "100" || len(r.Query["status"]) != 0 {
			t.Errorf("query = %v", r.Query)
		}
		from, err := time.Parse(time.RFC3339Nano, r.Query["from"][0])
		if err != nil || time.Since(from) < 23*time.Hour || time.Since(from) > 25*time.Hour {
			t.Errorf("from = %v (%v), want ~24h ago", r.Query["from"], err)
		}
	}
}

func TestMetrics_FiltersAndSince(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(metricsRunsPage("", false))})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewMetricsCmd(), "--since", "2024-01-01T00:00:00Z", "--status", "completed,failed",
		"--app", "app-1", "--function", "fn-1,fn-2")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	q := rec.last(t).Query
	if strings.Join(q["status"], ",") != "COMPLETED,FAILED" || strings.Join(q["functionId"], ",") != "fn-1,fn-2" ||
		strings.Join(q["appId"], ",") != "app-1" || q["from"][0] != "2024-01-01T00:00:00Z" {
		t.Errorf("query = %v", q)
	}
	m := decodeObject(t, got)
	if m["period"] != "2024-01-01T00:00:00Z" || m["total"] != 0.0 || m["successRate"] != 0.0 || m["p50Ms"] != 0.0 {
		t.Errorf("empty metrics = %v", m)
	}
}

func TestMetrics_Text(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": metricsMixedRuns(t)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, err := runCmd(t, NewMetricsCmd(), "--since", "1h")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"Metrics (last 1h):", "Total runs:    11", "Queued:        1", "Running:       1", "Completed:     4",
		"Paused:        1", "Failed:        1", "Cancelled:     1", "Skipped:       1", "Success rate:  57.1% of 7 finished",
		"Failure rate:  14.3%", "Duration (4 samples):", "P50:  1s", "P90:  2s", "P99:  2s",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("text missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "truncated") {
		t.Errorf("no truncation note expected:\n%s", got)
	}
}

func TestMetrics_TableWithoutSamples(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/runs": jsonOK(metricsRunsPage("", false, metricsRun("r1", "QUEUED", ""))),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, err := runCmd(t, NewMetricsCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(got, "Total runs:    1") || !strings.Contains(got, "Success rate:  0.0% of 0 finished") {
		t.Errorf("summary = %s", got)
	}
	if strings.Contains(got, "Duration") || strings.Contains(got, "Note:") {
		t.Errorf("no duration block or note expected:\n%s", got)
	}
}

func TestMetrics_Truncated(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(metricsSinglePage)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, stderr, err := runCmdStderr(t, NewMetricsCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rec.all()) != maxPages {
		t.Errorf("requests = %d, want %d", len(rec.all()), maxPages)
	}
	if !strings.Contains(got, "Note: results truncated at 50 runs") || !strings.Contains(stderr, "continue with --after more") {
		t.Errorf("stdout=%s\nstderr=%s", got, stderr)
	}

	state.Output = testOutputJSON
	got, _, err = runCmdStderr(t, NewMetricsCmd())
	if err != nil {
		t.Fatal(err)
	}
	if m := decodeObject(t, got); m["truncated"] != true || m["total"] != float64(maxPages) {
		t.Errorf("metrics = %v", m)
	}
}

func TestMetrics_Fields(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": metricsMixedRuns(t)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText
	output.SetFields([]string{"total", "failed"})

	got, err := runCmd(t, NewMetricsCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "total: 11\nfailed: 1\n" {
		t.Errorf("--fields output = %q", got)
	}
}

func TestMetrics_Validation(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	for _, args := range [][]string{
		{"--function", "fn-1"},
		{"--since", "bogus"},
		{"--status", "DONE"},
	} {
		_, err := runCmd(t, NewMetricsCmd(), args...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if _, err := runCmd(t, NewMetricsCmd(), "extra"); err == nil {
		t.Error("metrics takes no arguments")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("validation failures must not call the API, got %d requests", n)
	}
}

func TestMetrics_APIError(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonStatus(http.StatusBadRequest, v2BadRequest)})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewMetricsCmd())
	requireErrContains(t, err, "querying runs")
	requireErrContains(t, err, "bad request")

	srv2, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	state.APIBaseURL = srv2.URL
	_, err = runCmd(t, NewMetricsCmd())
	requireExit(t, err, clierr.ExitAuth)
}

func TestMetrics_ComputeMetrics(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var runs []inngest.FunctionRun
	for i := 1; i <= 100; i++ {
		runs = append(runs, inngest.FunctionRun{Status: "COMPLETED", DurationMs: inngest.Millis(i * 10)})
	}
	end := start.Add(5 * time.Second)
	runs = append(runs,
		inngest.FunctionRun{Status: "FAILED", StartedAt: &start, EndedAt: &end},
		inngest.FunctionRun{Status: "RUNNING", StartedAt: &start},
		inngest.FunctionRun{Status: "CANCELLED", EndedAt: &end},
	)
	m := computeMetrics(runs, "7d", true)
	if m.Period != "7d" || !m.Truncated || m.Total != 103 || m.Completed != 100 || m.Failed != 1 || m.Running != 1 || m.Cancelled != 1 {
		t.Errorf("counts = %+v", m)
	}
	if m.Finished != 102 || m.SuccessRate != 98.0 || m.FailureRate != 1.0 {
		t.Errorf("rates = %+v", m)
	}
	// 101 sorted samples: 10..1000 then 5000.
	if m.DurationSamples != 101 || m.P50Ms != 510 || m.P90Ms != 910 || m.P99Ms != 1000 {
		t.Errorf("percentiles = %+v", m)
	}

	if empty := computeMetrics(nil, "1h", false); empty != (runMetrics{Period: "1h"}) {
		t.Errorf("empty = %+v", empty)
	}
	if one := computeMetrics([]inngest.FunctionRun{{Status: "COMPLETED", DurationMs: 42}}, "1h", false); one.P50Ms != 42 || one.P99Ms != 42 || one.SuccessRate != 100 {
		t.Errorf("single = %+v", one)
	}
}

func TestMetrics_Percent(t *testing.T) {
	for _, tc := range []struct {
		part, whole int
		want        float64
	}{{1, 3, 33.3}, {2, 3, 66.7}, {1, 8, 12.5}, {0, 5, 0}, {5, 5, 100}} {
		if got := percent(tc.part, tc.whole); got != tc.want {
			t.Errorf("percent(%d, %d) = %v, want %v", tc.part, tc.whole, got, tc.want)
		}
	}
}

// backlogRun returns a v2 run in app with function fn (no function when fn is empty).
func backlogRun(id, status, app, fn string) string {
	s := `{"id":"` + id + `","status":"` + status + `","app":{"id":"` + app + `"}`
	if fn != "" {
		s += `,"function":{"id":"` + fn + `","name":"Name ` + fn + `"}`
	}
	return s + "}"
}

func TestBacklog_GroupsAndSorts(t *testing.T) {
	page := metricsRunsPage("", false,
		backlogRun("r1", "QUEUED", "app-1", "fn-1"),
		backlogRun("r2", "QUEUED", "app-2", "fn-1"),
		backlogRun("r3", "RUNNING", "app-1", "fn-2"),
		backlogRun("r4", "QUEUED", "app-1", "fn-1"),
		backlogRun("r5", "RUNNING", "app-1", "fn-2"),
		backlogRun("r6", "RUNNING", "app-1", "fn-1"),
		backlogRun("r7", "RUNNING", "app-1", "fn-2"),
		backlogRun("r8", "QUEUED", "app-3", ""),
	)
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(page)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewBacklogCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	q := rec.last(t).Query
	if strings.Join(q["status"], ",") != "QUEUED,RUNNING" || q["limit"][0] != "100" || len(q["from"]) != 1 {
		t.Errorf("query = %v", q)
	}

	items, pg := decodeList(t, got)
	if pg["hasMore"] != false {
		t.Errorf("page = %v", pg)
	}
	want := []struct {
		fn, name, app          string
		queued, running, total float64
	}{
		{"fn-1", "Name fn-1", "app-1", 2, 1, 3},
		{"fn-2", "Name fn-2", "app-1", 0, 3, 3},
		{"fn-1", "Name fn-1", "app-2", 1, 0, 1},
		{"", "", "app-3", 1, 0, 1},
	}
	if len(items) != len(want) {
		t.Fatalf("items = %v", items)
	}
	for i, w := range want {
		it := items[i]
		if it["functionId"] != w.fn || it["appId"] != w.app || it["queued"] != w.queued || it["running"] != w.running || it["total"] != w.total {
			t.Errorf("item %d = %v, want %+v", i, it, w)
		}
		name, hasName := it["function"]
		if (w.name == "" && hasName) || (w.name != "" && name != w.name) {
			t.Errorf("item %d function = %v, want %q", i, name, w.name)
		}
	}
}

func TestBacklog_FiltersAndEmpty(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(metricsRunsPage("", false))})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewBacklogCmd(), "--status", "queued", "--app", "app-1", "--function", "fn-1", "--since", "1h")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	q := rec.last(t).Query
	if strings.Join(q["status"], ",") != "QUEUED" || q["appId"][0] != "app-1" || q["functionId"][0] != "fn-1" {
		t.Errorf("query = %v", q)
	}
	from, err := time.Parse(time.RFC3339Nano, q["from"][0])
	if err != nil || time.Since(from) < 59*time.Minute || time.Since(from) > 61*time.Minute {
		t.Errorf("from = %v (%v), want ~1h ago", q["from"], err)
	}
	items, page := decodeList(t, got)
	if len(items) != 0 || page["hasMore"] != false {
		t.Errorf("items = %v page = %v", items, page)
	}
	if !strings.Contains(got, `"data": []`) {
		t.Errorf("empty backlog must print an empty array:\n%s", got)
	}
}

func TestBacklog_Truncated(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(metricsSinglePage)})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewBacklogCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["total"] != float64(maxPages) || items[0]["queued"] != float64(maxPages) {
		t.Errorf("items = %v", items)
	}
	if page["hasMore"] != true || page["cursor"] != "more" || !strings.Contains(stderr, "continue with --after more") {
		t.Errorf("page = %v stderr = %q", page, stderr)
	}
}

func TestBacklog_TableOutput(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/runs": jsonOK(metricsRunsPage("", false, backlogRun("r1", "RUNNING", "app-1", "fn-1"))),
	})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, err := runCmd(t, NewBacklogCmd())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"FUNCTION_ID", "APP_ID", "QUEUED", "RUNNING", "TOTAL", "fn-1", "Name fn-1"} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
}

func TestBacklog_ValidationAndErrors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonStatus(http.StatusBadRequest, v2BadRequest)})
	setupCloudState(t, srv.URL)
	for _, args := range [][]string{
		{"--function", "fn-1"},
		{"--since", "yesterday"},
		{"--status", "BOGUS"},
		{"--status", "queued,failed"},
	} {
		_, err := runCmd(t, NewBacklogCmd(), args...)
		requireExit(t, err, clierr.ExitUsage)
	}
	if got := len(rec.all()); got != 0 {
		t.Errorf("invalid filters made %d requests", got)
	}
	_, err := runCmd(t, NewBacklogCmd())
	requireErrContains(t, err, "querying runs")
	if _, err := runCmd(t, NewBacklogCmd(), "extra"); err == nil {
		t.Error("backlog takes no arguments")
	}
}

func TestBacklog_GroupRunsByFunction(t *testing.T) {
	if got := groupRunsByFunction(nil); got == nil || len(got) != 0 {
		t.Errorf("empty = %#v, want a non-nil empty slice", got)
	}
	runs := []inngest.FunctionRun{
		{Status: "FAILED", AppID: "a", FunctionID: "f"},
		{Status: "QUEUED", AppID: "a", FunctionID: "f", Function: &inngest.FunctionRef{Name: "ignored later"}},
		{Status: "RUNNING", AppID: "b", FunctionID: "g", Function: &inngest.FunctionRef{Name: "G"}},
		{Status: "RUNNING", AppID: "b", FunctionID: "g"},
		{Status: "QUEUED", AppID: "b", FunctionID: "g"},
	}
	got := groupRunsByFunction(runs)
	want := []backlogEntry{
		{FunctionID: "g", Function: "G", AppID: "b", Queued: 1, Running: 2, Total: 3},
		{FunctionID: "f", AppID: "a", Queued: 1, Running: 0, Total: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
