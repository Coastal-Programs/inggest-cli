package inngest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccountAndUsage(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/account": staticRoute(`{"data": {"id": "acct", "email": "a@b.c", "name": "Acme"}}`),
		"GET /v2/account/usage": staticRoute(`{"data": {"executions": "1234", "executionsLimit": "5000",
			"executionCap": {"limit": "6000", "enforced": true}, "seats": {"used": 3}, "limits": {"workers": "10"}}}`),
	})
	c := newCloudClient(srv)
	account, err := c.GetAccount(context.Background())
	if err != nil || account.ID != "acct" || account.Name != "Acme" {
		t.Fatalf("GetAccount = (%+v, %v)", account, err)
	}
	usage, err := c.GetAccountUsage(context.Background())
	if err != nil || usage.Executions != 1234 || *usage.ExecutionsLimit != 5000 || !usage.ExecutionCap.Enforced ||
		usage.Seats.Used != 3 || *usage.Limits.Workers != 10 {
		t.Fatalf("GetAccountUsage = (%+v, %v)", usage, err)
	}
	b, _ := json.Marshal(usage)
	if !strings.Contains(string(b), `"executions":1234`) {
		t.Errorf("usage must print numbers: %s", b)
	}

	failing := newErrorServer(t, http.StatusUnauthorized, testUnauthorized)
	if _, err := newCloudClient(failing).GetAccount(context.Background()); !IsAuthError(err) {
		t.Errorf("GetAccount err = %v", err)
	}
	if _, err := newCloudClient(failing).GetAccountUsage(context.Background()); !IsAuthError(err) {
		t.Errorf("GetAccountUsage err = %v", err)
	}
}

func TestListKeys(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/keys/events":  staticRoute(`{"data": [{"id": "k1", "name": "Default", "environment": "prod", "key": "evt-secret"}], "page": {"hasMore": false}}`),
		"GET /v2/keys/signing": staticRoute(`{"data": [{"id": "k2", "key": "signkey-prod-00"}], "page": {"hasMore": false}}`),
	})
	c := newCloudClient(srv)
	events, err := c.ListKeys(context.Background(), "event")
	if err != nil || len(events) != 1 || events[0].Type != "event" || events[0].Key != "evt-secret" {
		t.Fatalf("event keys = (%+v, %v)", events, err)
	}
	signing, err := c.ListKeys(context.Background(), "signing")
	if err != nil || len(signing) != 1 || signing[0].Type != "signing" {
		t.Fatalf("signing keys = (%+v, %v)", signing, err)
	}
	if _, err := c.ListKeys(context.Background(), "bogus"); err == nil {
		t.Error("unknown key type must fail")
	}
	failing := newErrorServer(t, http.StatusForbidden, testUnauthorized)
	if _, err := newCloudClient(failing).ListKeys(context.Background(), "event"); !IsAuthError(err) {
		t.Errorf("err = %v", err)
	}
}

func TestWebhooks(t *testing.T) {
	hook := `{"id": "wh1", "name": "Stripe", "url": "https://inn.gs/e/x", "transform": "fn", "eventFilter": {"events": ["a"], "filter": "DENY"}}`
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/webhooks": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"limit": {"10"}})
			return `{"data": [` + hook + `], "page": {"cursor": "c", "hasMore": true}}`
		},
		"POST /v2/webhooks": func(t *testing.T, r *http.Request) string {
			body := decodeJSONBody(t, r)
			filter, _ := body["eventFilter"].(map[string]any)
			if body["name"] != "Stripe" || body["transform"] != "fn" || filter["filter"] != "DENY" {
				t.Errorf("create body = %v", body)
			}
			if _, ok := body["response"]; ok {
				t.Error("empty response must be omitted")
			}
			return `{"data": ` + hook + `}`
		},
		"POST /v2/webhooks/wh1": func(t *testing.T, r *http.Request) string {
			if body := decodeJSONBody(t, r); body["name"] != "New" || len(body) != 1 {
				t.Errorf("update body = %v", body)
			}
			return `{"data": ` + hook + `}`
		},
	})
	c := newCloudClient(srv)
	hooks, page, err := c.ListWebhooks(context.Background(), ListOptions{Limit: 10})
	if err != nil || len(hooks) != 1 || hooks[0].EventFilter.Filter != "DENY" || !page.HasMore {
		t.Fatalf("ListWebhooks = (%+v, %+v, %v)", hooks, page, err)
	}
	created, err := c.CreateWebhook(context.Background(), WebhookInput{Name: "Stripe", Transform: "fn",
		EventFilter: &EventFilter{Events: []string{"a"}, Filter: "DENY"}})
	if err != nil || created.ID != "wh1" {
		t.Fatalf("CreateWebhook = (%+v, %v)", created, err)
	}
	if _, err := c.UpdateWebhook(context.Background(), "wh1", WebhookUpdate{Name: "New"}); err != nil {
		t.Fatal(err)
	}

	failing := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "validation_error", "message": "bad transform"}]}`)
	fc := newCloudClient(failing)
	if _, _, err := fc.ListWebhooks(context.Background(), ListOptions{}); err == nil {
		t.Error("ListWebhooks must fail")
	}
	if _, err := fc.CreateWebhook(context.Background(), WebhookInput{}); err == nil {
		t.Error("CreateWebhook must fail")
	}
	if _, err := fc.UpdateWebhook(context.Background(), "wh1", WebhookUpdate{}); err == nil {
		t.Error("UpdateWebhook must fail")
	}
}

func TestEnvironmentCreateAndArchive(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/envs": func(t *testing.T, r *http.Request) string {
			body := decodeJSONBody(t, r)
			if body["name"] != "feature-x" {
				t.Errorf("body = %v", body)
			}
			return `{"data": {"id": "env-1", "name": "feature-x", "type": "BRANCH"}}`
		},
		"PATCH /v2/envs/env-1": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != `{"isArchived":true}` {
				t.Errorf("patch body = %s", body)
			}
			return `{"data": {"id": "env-1", "name": "feature-x", "type": "BRANCH", "isArchived": true}}`
		},
	})
	c := newCloudClient(srv)
	env, err := c.CreateEnvironment(context.Background(), "feature-x", "")
	if err != nil || env.Type != "BRANCH" {
		t.Fatalf("CreateEnvironment = (%+v, %v)", env, err)
	}
	archived, err := c.SetEnvironmentArchived(context.Background(), "env-1", true)
	if err != nil || !archived.IsArchived {
		t.Fatalf("SetEnvironmentArchived = (%+v, %v)", archived, err)
	}

	withID, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/envs": func(t *testing.T, r *http.Request) string {
			if body := decodeJSONBody(t, r); body["id"] != "fx" {
				t.Errorf("body = %v", body)
			}
			return `{"data": {"id": "fx", "name": "feature-x"}}`
		},
	})
	if env, err := newCloudClient(withID).CreateEnvironment(context.Background(), "feature-x", "fx"); err != nil || env.Type != "PRODUCTION" {
		t.Fatalf("CreateEnvironment(id) = (%+v, %v)", env, err)
	}

	failing := newErrorServer(t, http.StatusConflict, `{"errors": [{"code": "resource_already_exists", "message": "exists"}]}`)
	if _, err := newCloudClient(failing).CreateEnvironment(context.Background(), "x", ""); err == nil {
		t.Error("CreateEnvironment must fail")
	}
	if _, err := newCloudClient(failing).SetEnvironmentArchived(context.Background(), "x", false); err == nil {
		t.Error("SetEnvironmentArchived must fail")
	}
}

func TestSetFunctionPaused(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/functions/" + testAppID1 + "-" + testFnID1 + "/pause": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != "" {
				t.Errorf("pause must send no body, got %q", body)
			}
			return `{"data": {"id": "` + testFnID1 + `", "isPaused": true}}`
		},
		"POST /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/resume": staticRoute(`{"data": {"id": "` + testFnID1 + `"}}`),
	})
	c := newCloudClient(srv)
	fn, err := c.SetFunctionPaused(context.Background(), testAppID1, testAppID1+"-"+testFnID1, true)
	if err != nil || !fn.IsPaused {
		t.Fatalf("pause = (%+v, %v)", fn, err)
	}
	if fn, err := c.SetFunctionPaused(context.Background(), testAppID1, testFnID1, false); err != nil || fn.IsPaused {
		t.Fatalf("resume = (%+v, %v)", fn, err)
	}
	failing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(failing).SetFunctionPaused(context.Background(), testAppID1, "x", true); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
}

func TestSetFunctionsPaused(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/functions/pause": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != `{"functionIds":["`+testAppID1+`-`+testFnID1+`","`+testFnID2+`"]}` {
				t.Errorf("body = %s", body)
			}
			return `{"data": [{"functionId": "` + testFnID1 + `", "function": {"id": "` + testFnID1 + `", "isPaused": true}},
				{"functionId": "` + testFnID2 + `", "error": {"code": "not_found", "message": "function not found"}}]}`
		},
		"POST /v2/apps/" + testAppID1 + "/functions/resume": staticRoute(`{"data": []}`),
	})
	c := newCloudClient(srv)
	results, err := c.SetFunctionsPaused(context.Background(), testAppID1, []string{testAppID1 + "-" + testFnID1, testFnID2}, true)
	if err != nil || len(results) != 2 || !results[0].Function.IsPaused || results[1].Error.Code != "not_found" {
		t.Fatalf("results = (%+v, %v)", results, err)
	}
	if _, err := c.SetFunctionsPaused(context.Background(), testAppID1, []string{testFnID1}, false); err != nil {
		t.Fatal(err)
	}
	failing := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "too many"}]}`)
	if _, err := newCloudClient(failing).SetFunctionsPaused(context.Background(), testAppID1, nil, true); err == nil {
		t.Error("expected an error")
	}
}

func TestCreateReplayAndCancelFunctionRuns(t *testing.T) {
	from := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/replays": func(t *testing.T, r *http.Request) string {
			want := `{"name":"r1","from":"2026-09-01T00:00:00Z","until":"2026-09-01T01:00:00Z","statuses":["FAILED"]}`
			if body := readBody(t, r); body != want {
				t.Errorf("replay body = %s", body)
			}
			return `{"data": {"id": "rep1", "name": "r1", "functionId": "` + testFnID1 + `", "statuses": ["FAILED"]}}`
		},
		"POST /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/cancellations": func(t *testing.T, r *http.Request) string {
			want := `{"from":"2026-09-01T00:00:00Z","until":"2026-09-01T01:00:00Z","if":"event.data.x == 1"}`
			if body := readBody(t, r); body != want {
				t.Errorf("cancellation body = %s", body)
			}
			return `{"data": {"id": "can1", "appId": "` + testAppID1 + `", "functionId": "` + testFnID1 + `", "if": "event.data.x == 1"}}`
		},
	})
	c := newCloudClient(srv)
	replay, err := c.CreateReplay(context.Background(), testAppID1, testFnID1, ReplayInput{Name: "r1", From: from, Until: until, Statuses: []string{"FAILED"}})
	if err != nil || replay.ID != "rep1" {
		t.Fatalf("CreateReplay = (%+v, %v)", replay, err)
	}
	cancellation, err := c.CancelFunctionRuns(context.Background(), testAppID1, testFnID1, CancellationInput{From: from, Until: until, If: "event.data.x == 1"})
	if err != nil || cancellation.ID != "can1" || cancellation.If != "event.data.x == 1" {
		t.Fatalf("CancelFunctionRuns = (%+v, %v)", cancellation, err)
	}

	failing := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "bad range"}]}`)
	fc := newCloudClient(failing)
	if _, err := fc.CreateReplay(context.Background(), testAppID1, testFnID1, ReplayInput{}); err == nil {
		t.Error("CreateReplay must fail")
	}
	if _, err := fc.CancelFunctionRuns(context.Background(), testAppID1, testFnID1, CancellationInput{}); err == nil {
		t.Error("CancelFunctionRuns must fail")
	}
}

func TestCancellationsV1(t *testing.T) {
	var deleted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("v1 requests must be authenticated")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/cancellations":
			writeJSON(w, http.StatusOK, `{"data": [{"id": "01CAN", "name": "cleanup", "app_id": "uuid", "function_id": "send",
				"started_after": "2026-09-01T00:00:00Z", "started_before": "2026-09-02T00:00:00Z", "if": "x", "kind": "run",
				"created_at": "2026-09-01T00:00:00Z"}, {"id": "02CAN", "name": null, "if": null, "kind": 1}]}`)
		case "DELETE /v1/cancellations/01CAN":
			deleted = true
			writeJSON(w, http.StatusOK, `{"data": {"ok": true}}`)
		case "POST /v1/signals":
			if body := decodeJSONBody(t, r); body["signal"] != "approve" {
				t.Errorf("signal body = %v", body)
			}
			writeJSON(w, http.StatusOK, `{"data": {"run_id": "`+testRunID1+`"}}`)
		default:
			writeJSON(w, http.StatusNotFound, `{"error": "No signal found", "status": 404}`)
		}
	}))
	defer srv.Close()
	c := signingKeyClient(srv)

	list, err := c.ListCancellations(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("ListCancellations = (%+v, %v)", list, err)
	}
	if got := list[0]; got.Name != "cleanup" || got.FunctionID != "send" || got.If != "x" || got.Kind != "run" || got.From == nil || got.Until == nil {
		t.Errorf("first = %+v", got)
	}
	if got := list[1]; got.Name != "" || got.If != "" || got.Kind != "1" {
		t.Errorf("second = %+v", got)
	}

	if err := c.DeleteCancellation(context.Background(), "01CAN"); err != nil || !deleted {
		t.Fatalf("DeleteCancellation = %v (deleted %v)", err, deleted)
	}
	if err := c.DeleteCancellation(context.Background(), "missing"); !IsNotFound(err) {
		t.Errorf("delete missing = %v", err)
	}

	runID, err := c.SendSignal(context.Background(), "approve", nil)
	if err != nil || runID != testRunID1 {
		t.Fatalf("SendSignal = (%q, %v)", runID, err)
	}

	unmatched := newErrorServer(t, http.StatusNotFound, `{"error": "No signal found"}`)
	if _, err := signingKeyClient(unmatched).SendSignal(context.Background(), "nope", map[string]any{"a": 1}); !IsNotFound(err) {
		t.Errorf("unmatched signal = %v", err)
	}
	if _, err := signingKeyClient(unmatched).ListCancellations(context.Background()); !IsNotFound(err) {
		t.Errorf("list error = %v", err)
	}

	apiKeyOnly := newCloudClient(newUnusedServer(t))
	if _, err := apiKeyOnly.ListCancellations(context.Background()); !errors.Is(err, ErrV1NeedsSigningKey) {
		t.Errorf("API key on v1 = %v", err)
	}
}

func TestFormatJSONScalar(t *testing.T) {
	for in, want := range map[string]string{`"run"`: "run", `2`: "2", ``: "", `null`: ""} {
		if got := formatJSONScalar(json.RawMessage(in)); got != want {
			t.Errorf("formatJSONScalar(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestRunJobsAndScores(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/runs/" + testRunID1 + "/jobs":
			writeJSON(w, http.StatusOK, `{"data": [{"JobID": "j1", "kind": "edge", "at": "`+testTimeQueued+`", "position": 3, "attempt": 1, "Raw": {"id": "q"}}]}`)
		case "GET /v1/runs/empty/jobs":
			writeJSON(w, http.StatusOK, `{"data": null}`)
		case "POST /v2/runs/" + testRunID1 + "/scores":
			if body := readBody(t, r); body != `[{"name":"accuracy","value":0.9,"stepId":"s1"}]` {
				t.Errorf("scores body = %s", body)
			}
			writeJSON(w, http.StatusOK, `{"data": [{"runId": "`+testRunID1+`", "name": "accuracy", "value": 0.9, "stepId": "s1"}]}`)
		default:
			writeJSON(w, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "bad"}], "error": "bad"}`)
		}
	}))
	defer srv.Close()
	c := signingKeyClient(srv)

	jobs, err := c.GetRunJobs(context.Background(), testRunID1)
	if err != nil || len(jobs) != 1 || jobs[0].ID != "j1" || jobs[0].Position != 3 || string(jobs[0].Raw) != `{"id": "q"}` {
		t.Fatalf("GetRunJobs = (%+v, %v)", jobs, err)
	}
	if empty, err := c.GetRunJobs(context.Background(), "empty"); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty jobs = (%v, %v)", empty, err)
	}
	if _, err := c.GetRunJobs(context.Background(), "bad"); err == nil {
		t.Error("expected an error")
	}
	var job RunJob
	if err := json.Unmarshal([]byte(`"not an object"`), &job); err == nil {
		t.Error("RunJob must reject non-objects")
	}

	scores, err := c.CreateScores(context.Background(), testRunID1, []Score{{RunID: "ignored", Name: "accuracy", Value: json.RawMessage(`0.9`), StepID: "s1"}})
	if err != nil || len(scores) != 1 || scores[0].RunID != testRunID1 {
		t.Fatalf("CreateScores = (%+v, %v)", scores, err)
	}
	if _, err := c.CreateScores(context.Background(), "bad", []Score{{Name: "x", Value: json.RawMessage(`1`)}}); err == nil {
		t.Error("expected an API error")
	}
	if _, err := c.CreateScores(context.Background(), testRunID1, nil); err == nil {
		t.Error("an empty score list must fail")
	}
	if _, err := c.CreateScores(context.Background(), testRunID1, make([]Score, MaxScoresPerRequest+1)); err == nil {
		t.Error("more than 100 scores must fail")
	}
}

func TestInsights(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/insights/tables": staticRoute(`{"data": [{"name": "runs", "description": "Function runs", "columns": [{"name": "id", "type": "String"}]}]}`),
		"POST /v2/insights/query": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != `{"query":"SELECT 1"}` {
				t.Errorf("query body = %s", body)
			}
			return `{"data": {"columns": [{"name": "x", "type": "NUMBER"}], "rows": [{"values": [1]}],
				"diagnostics": [{"severity": "WARNING", "message": "slow"}, {"severity": "ERROR", "message": "bad column"}],
				"info": {"primaryTable": "runs", "tables": ["runs"], "limited": true}}}`
		},
		"POST /v2/insights/query/prompt": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != `{"prompt":"failed runs"}` {
				t.Errorf("prompt body = %s", body)
			}
			return `{"data": {"sql": "SELECT * FROM runs", "summary": "All runs"}}`
		},
	})
	c := newCloudClient(srv)
	tables, err := c.ListInsightsTables(context.Background())
	if err != nil || len(tables) != 1 || tables[0].Columns[0].Name != "id" {
		t.Fatalf("tables = (%+v, %v)", tables, err)
	}
	result, err := c.QueryInsights(context.Background(), "SELECT 1")
	if err != nil || len(result.Rows) != 1 || !result.Info.Limited {
		t.Fatalf("query = (%+v, %v)", result, err)
	}
	if fatal := result.FatalDiagnostics(); len(fatal) != 1 || fatal[0] != "bad column" {
		t.Errorf("fatal = %v", fatal)
	}
	prompt, err := c.GenerateInsightsQuery(context.Background(), "failed runs")
	if err != nil || prompt.SQL != "SELECT * FROM runs" {
		t.Fatalf("prompt = (%+v, %v)", prompt, err)
	}

	empty, _ := newV2Server(t, map[string]v2Route{"POST /v2/insights/query": staticRoute(`{"data": {"columns": []}}`)})
	if result, err := newCloudClient(empty).QueryInsights(context.Background(), "x"); err != nil || result.Rows == nil {
		t.Fatalf("empty rows = (%+v, %v)", result, err)
	}

	failing := newErrorServer(t, http.StatusNotImplemented, `{"errors": [{"code": "not_implemented", "message": "not in dev"}]}`)
	fc := newCloudClient(failing)
	if _, err := fc.ListInsightsTables(context.Background()); err == nil {
		t.Error("tables must fail")
	}
	if _, err := fc.QueryInsights(context.Background(), "x"); err == nil {
		t.Error("query must fail")
	}
	if _, err := fc.GenerateInsightsQuery(context.Background(), "x"); err == nil {
		t.Error("prompt must fail")
	}
}

func TestSessions(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/sessions": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"search": {"conv"}, "limit": {"5"}})
			return `{"data": [{"id": "conversationId"}], "page": {"hasMore": false}}`
		},
		"GET /v2/sessions/conversationId": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"search": {"abc"}, "from": {"2026-09-01T00:00:00Z"}, "until": {"2026-09-02T00:00:00Z"}})
			return `{"data": [{"id": "abc", "runCount": 4, "failedRunCount": 1, "failureRate": 0.25, "functions": [{"id": "f", "app": {"id": "a"}}]}], "page": {"cursor": "c", "hasMore": true}}`
		},
		"GET /v2/sessions/conversationId/a/b c/runs": func(t *testing.T, r *http.Request) string {
			if r.URL.EscapedPath() != "/v2/sessions/conversationId/a/b%20c/runs" {
				t.Errorf("escaped path = %s", r.URL.EscapedPath())
			}
			requireNoQuery(t, r, "from", "until")
			return `{"data": [{"id": "r1", "status": "FAILED", "function": {"id": "f", "app": {"id": "a"}}}], "page": {"hasMore": false}}`
		},
	})
	c := newCloudClient(srv)
	until := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	tr := TimeRange{From: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Until: &until}

	keys, _, err := c.ListSessionKeys(context.Background(), "conv", ListOptions{Limit: 5})
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = (%+v, %v)", keys, err)
	}
	sessions, page, err := c.ListSessions(context.Background(), "conversationId", "abc", tr, ListOptions{})
	if err != nil || len(sessions) != 1 || sessions[0].FailureRate != 0.25 || !page.HasMore {
		t.Fatalf("sessions = (%+v, %+v, %v)", sessions, page, err)
	}
	if refs := sessions[0].Functions; len(refs) != 1 || refs[0].App == nil || refs[0].App.ID != "a" {
		t.Errorf("session functions = %+v, want one function with app ID a", refs)
	}
	runs, _, err := c.ListSessionRuns(context.Background(), "conversationId", "a/b c", TimeRange{}, ListOptions{})
	if err != nil || len(runs) != 1 || runs[0].Status != "FAILED" {
		t.Fatalf("runs = (%+v, %v)", runs, err)
	}
	if fn := runs[0].Function; fn == nil || fn.App == nil || fn.App.ID != "a" {
		t.Errorf("session run function = %+v, want app ID a", fn)
	}

	failing := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "bad"}]}`)
	fc := newCloudClient(failing)
	if _, _, err := fc.ListSessionKeys(context.Background(), "", ListOptions{}); err == nil {
		t.Error("keys must fail")
	}
	if _, _, err := fc.ListSessions(context.Background(), "k", "", TimeRange{}, ListOptions{}); err == nil {
		t.Error("sessions must fail")
	}
	if _, _, err := fc.ListSessionRuns(context.Background(), "k", "i", TimeRange{}, ListOptions{}); err == nil {
		t.Error("session runs must fail")
	}
}

func TestExperiments(t *testing.T) {
	experiment := `{"id": "exp", "function": {"id": "` + testFnID1 + `", "app": {"id": "a"}}, "selectionStrategy": "weighted", "variants": ["a", "b"], "variantCount": 2, "totalRuns": 10}`
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/experiments": func(t *testing.T, r *http.Request) string {
			if r.URL.Query().Get("appId") == "" {
				requireNoQuery(t, r, "appId")
			}
			return `{"data": [` + experiment + `], "page": {"hasMore": false}}`
		},
		"GET /v2/apps/" + testAppID1 + "/functions/" + testAppID1 + "-" + testFnID1 + "/experiments": staticRoute(`{"data": [` + experiment + `], "page": {"hasMore": false}}`),
		"GET /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/experiments/exp/v2": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"variant": {"a"}})
			return `{"data": {"id": "exp/v2", "variants": [{"variantName": "a", "runCount": 5, "metrics": [{"key": "accuracy", "avg": 0.8, "min": 0.5, "max": 1}]}],
				"variantWeights": [{"variantName": "a", "weight": 0.5}]}}`
		},
	})
	c := newCloudClient(srv)
	for _, tc := range []struct{ app, fn string }{{"", ""}, {testAppID1, ""}, {testAppID1, testAppID1 + "-" + testFnID1}} {
		list, _, err := c.ListExperiments(context.Background(), tc.app, tc.fn, TimeRange{}, ListOptions{})
		if err != nil || len(list) != 1 || list[0].TotalRuns != 10 {
			t.Fatalf("ListExperiments(%q, %q) = (%+v, %v)", tc.app, tc.fn, list, err)
		}
		if fn := list[0].Function; fn == nil || fn.App == nil || fn.App.ID != "a" {
			t.Errorf("ListExperiments(%q, %q) function = %+v, want app ID a", tc.app, tc.fn, fn)
		}
	}
	detail, err := c.GetExperiment(context.Background(), testAppID1, testFnID1, "exp/v2", "a", TimeRange{})
	if err != nil || len(detail.Variants) != 1 || detail.Variants[0].Metrics[0].Avg != 0.8 || detail.VariantWeights[0].Weight != 0.5 {
		t.Fatalf("GetExperiment = (%+v, %v)", detail, err)
	}

	failing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	fc := newCloudClient(failing)
	if _, _, err := fc.ListExperiments(context.Background(), "", "", TimeRange{}, ListOptions{}); !IsNotFound(err) {
		t.Errorf("list err = %v", err)
	}
	if _, err := fc.GetExperiment(context.Background(), "a", "f", "e", "", TimeRange{}); !IsNotFound(err) {
		t.Errorf("get err = %v", err)
	}
}
