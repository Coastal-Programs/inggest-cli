package inngest

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const testV2Run = `{
  "id": "` + testRunID1 + `",
  "status": "COMPLETED",
  "app": {"id": "` + testAppID1 + `"},
  "function": {"id": "` + testFnID1 + `", "name": "` + testSendEmail + `", "slug": "` + testSlugSend + `", "app": {"id": "` + testAppID1 + `"}},
  "trigger": {"eventName": "` + testEventName + `", "eventIds": ["` + testEventID1 + `"], "cronSchedule": "", "isBatch": true, "batchId": "b1"},
  "queuedAt": "` + testTimeQueued + `",
  "startedAt": "` + testTimeStart + `",
  "endedAt": "` + testTimeEnd + `",
  "durationMs": "1000",
  "output": {"ok": true},
  "isDeferred": true,
  "deferredFrom": {"functionSlug": "parent", "functionName": "Parent"}
}`

func TestListRunsOptions_Query(t *testing.T) {
	until := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	deferred := false
	opts := ListRunsOptions{
		First:               500,
		After:               testCursor2,
		Status:              []string{"failed", "Skipped"},
		FunctionIDs:         []string{testFnID1, testFnID2},
		AppIDs:              []string{testAppID1},
		From:                time.Date(2026, 9, 1, 0, 0, 0, 0, time.FixedZone("plus8", 8*3600)),
		Until:               &until,
		TimeField:           "startedAt",
		Order:               "asc",
		Query:               `event.data.id == "x"`,
		IsDeferred:          &deferred,
		IncludeOutput:       true,
		IncludeDeferredFrom: true,
	}
	r, _ := http.NewRequest(http.MethodGet, "http://x/?"+opts.query().Encode(), nil)
	requireQuery(t, r, map[string][]string{
		"limit":      {"100"},
		"cursor":     {testCursor2},
		"status":     {"FAILED", "SKIPPED"},
		"functionId": {testFnID1, testFnID2},
		"appId":      {testAppID1},
		"from":       {"2026-08-31T16:00:00Z"},
		"until":      {"2026-09-02T00:00:00Z"},
		"timeField":  {"startedAt"},
		"order":      {"ASC"},
		"query":      {`event.data.id == "x"`},
		"isDeferred": {"false"},
		"include":    {"output", "deferredFrom"},
	})
	requireNoQuery(t, r, "includeOutput")
	if empty := (ListRunsOptions{}).query(); len(empty) != 0 {
		t.Errorf("zero options produced query %v", empty)
	}
}

func TestListRuns_Cloud(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Runs: func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"limit": {"20"}, "status": {"FAILED"}})
			return `{"data": [` + testV2Run + `], "page": {"cursor": "` + testCursor2 + `", "hasMore": true, "limit": 20}}`
		},
	})

	page, err := newCloudClient(srv).ListRuns(context.Background(), ListRunsOptions{First: 20, Status: []string{"failed"}})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if !page.Page.HasMore || page.Page.Cursor != testCursor2 {
		t.Errorf("page = %+v, want hasMore with cursor %s", page.Page, testCursor2)
	}
	if len(page.Runs) != 1 {
		t.Fatalf("got %d runs, want 1", len(page.Runs))
	}
	run := page.Runs[0]
	checks := map[string][2]string{
		"ID":           {run.ID, testRunID1},
		"Status":       {run.Status, testStatusDone},
		"FunctionID":   {run.FunctionID, testFnID1},
		"AppID":        {run.AppID, testAppID1},
		"EventName":    {run.EventName, testEventName},
		"BatchID":      {run.BatchID, "b1"},
		"Fn.Slug":      {run.Function.Slug, testSlugSend},
		"Output":       {string(run.Output), `{"ok": true}`},
		"DeferredFrom": {run.DeferredFrom.FunctionSlug, "parent"},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", name, c[0], c[1])
		}
	}
	if run.DurationMs != 1000 || !run.IsBatch || !run.IsDeferred {
		t.Errorf("run = %+v", run)
	}
	if len(run.EventIDs) != 1 || run.EventIDs[0] != testEventID1 {
		t.Errorf("EventIDs = %v", run.EventIDs)
	}
	if run.StartedAt == nil || run.EndedAt.Sub(*run.StartedAt) != time.Second {
		t.Errorf("timestamps not decoded: started=%v ended=%v", run.StartedAt, run.EndedAt)
	}

	b, _ := json.Marshal(run)
	for _, key := range []string{`"functionId"`, `"appId"`, `"eventIds"`, `"batchId"`, `"deferredFrom"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON output missing camelCase key %s: %s", key, b)
		}
	}
}

func TestListRuns_DevUsesAPIV2WithoutCredentials(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/runs": staticRoute(`{"data": [` + testV2Run + `], "page": {"hasMore": false}}`),
	})
	c := NewClient(ClientOptions{DevServerURL: srv.URL, DevMode: true, SigningKey: testAPIKey})
	page, err := c.ListRuns(context.Background(), ListRunsOptions{})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(page.Runs) != 1 || page.Page.HasMore {
		t.Errorf("page = %+v", page)
	}
}

func TestListRuns_AuthError(t *testing.T) {
	srv := newErrorServer(t, http.StatusUnauthorized, testUnauthorized)
	_, err := newCloudClient(srv).ListRuns(context.Background(), ListRunsOptions{})
	if !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestListRuns_NoPage(t *testing.T) {
	srv := newErrorServer(t, http.StatusOK, `{"data": []}`)
	page, err := newCloudClient(srv).ListRuns(context.Background(), ListRunsOptions{})
	if err != nil || page.Page.HasMore || len(page.Runs) != 0 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
}

func TestV2Run_ToFunctionRun_Fallbacks(t *testing.T) {
	var r v2Run
	raw := `{"id":"x","status":"RUNNING","function":{"id":"f","app":{"id":"from-fn"}},"output":null}`
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	run := r.toFunctionRun()
	if run.AppID != "from-fn" {
		t.Errorf("AppID = %q, want app id from function.app", run.AppID)
	}
	if run.Output != nil || run.EventName != "" || run.DeferredFrom != nil {
		t.Errorf("unexpected data: %+v", run)
	}
}

func TestNormalizeJSON(t *testing.T) {
	tests := map[string]string{
		``:             ``,
		`null`:         ``,
		`{"a":1}`:      `{"a":1}`,
		`"{\"a\":1}"`:  `{"a":1}`,
		`"plain text"`: `"plain text"`,
		` [1,2] `:      ` [1,2] `,
		`"123"`:        `123`,
	}
	for in, want := range tests {
		if got := string(normalizeJSON(json.RawMessage(in))); got != want {
			t.Errorf("normalizeJSON(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestGetRun(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Runs + "/" + testRunID1: func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"include": {"output"}})
			requireNoQuery(t, r, "includeOutput")
			return `{"data": ` + testV2Run + `}`
		},
	})
	run, err := newCloudClient(srv).GetRun(context.Background(), testRunID1)
	if err != nil || run.ID != testRunID1 || string(run.Output) != `{"ok": true}` {
		t.Fatalf("run = %+v, err = %v", run, err)
	}
}

func TestGetRun_NotFound(t *testing.T) {
	srv := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	_, err := newCloudClient(srv).GetRun(context.Background(), testRunID1)
	if !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestGetRunTrace(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Runs + "/" + testRunID1 + "/trace": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"include": {"output"}})
			return `{"data": {"runId": "` + testRunID1 + `", "rootSpan": {
				"id": "root", "name": "run", "status": "COMPLETED", "durationMs": "5",
				"children": [{"id": "s1", "name": "step", "status": "COMPLETED", "stepId": "step-1", "stepOp": "RUN",
					"stepType": "step.run", "groupKind": "g", "origin": "o",
					"input": {"in": 1}, "output": {"out": 2},
					"metadata": [{"scope": "step", "kind": "ai", "values": {"model": "m"}, "isUser": true}]}]}}}`
		},
	})
	span, err := newCloudClient(srv).GetRunTrace(context.Background(), testRunID1)
	if err != nil {
		t.Fatalf("GetRunTrace: %v", err)
	}
	if span.ID != "root" || span.DurationMs != 5 || len(span.Children) != 1 {
		t.Fatalf("span = %+v", span)
	}
	child := span.Children[0]
	if child.StepType != "step.run" || child.GroupKind != "g" || child.Origin != "o" ||
		string(child.Input) != `{"in": 1}` || len(child.Metadata) != 1 || child.Metadata[0].Values["model"] != "m" {
		t.Errorf("child = %+v", child)
	}
}

func TestGetRunTrace_Error(t *testing.T) {
	srv := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(srv).GetRunTrace(context.Background(), testRunID1); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestCancelRun(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST " + testPathV2Runs + "/" + testRunID1 + "/cancel": func(t *testing.T, r *http.Request) string {
			if body := readBody(t, r); body != `{}` {
				t.Errorf("body = %q, want {}", body)
			}
			return `{"data": {"runId": "` + testRunID1 + `"}}`
		},
		"POST " + testPathV2Runs + "/" + testRunID2 + "/cancel": staticRoute(`{"data": {}}`),
	})
	c := newCloudClient(srv)
	if id, err := c.CancelRun(context.Background(), testRunID1); err != nil || id != testRunID1 {
		t.Fatalf("CancelRun = %q, %v", id, err)
	}
	if id, err := c.CancelRun(context.Background(), testRunID2); err != nil || id != testRunID2 {
		t.Fatalf("CancelRun fallback id = %q, %v", id, err)
	}
}

func TestCancelRun_AlreadyEnded(t *testing.T) {
	srv := newErrorServer(t, http.StatusConflict, `{"errors": [{"code": "run_already_ended", "message": "run has already ended"}]}`)
	_, err := newCloudClient(srv).CancelRun(context.Background(), testRunID1)
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.StatusCode != http.StatusConflict || apiErr.Code != "run_already_ended" {
		t.Fatalf("err = %v, want 409 run_already_ended", err)
	}
}

func TestRerunRun(t *testing.T) {
	var bodies []string
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST " + testPathV2Runs + "/" + testRunID1 + "/rerun": func(t *testing.T, r *http.Request) string {
			bodies = append(bodies, readBody(t, r))
			return `{"data": {"runId": "` + testRunID2 + `"}}`
		},
	})
	c := newCloudClient(srv)
	if id, err := c.RerunRun(context.Background(), testRunID1, nil); err != nil || id != testRunID2 {
		t.Fatalf("RerunRun = %q, %v", id, err)
	}
	from := &RerunFromStep{StepID: "step-1", Input: json.RawMessage(`[{"a":1}]`)}
	if _, err := c.RerunRun(context.Background(), testRunID1, from); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RerunRun(context.Background(), testRunID1, &RerunFromStep{StepID: "s"}); err != nil {
		t.Fatal(err)
	}
	want := []string{`{}`, `{"fromStep":{"stepId":"step-1","input":[{"a":1}]}}`, `{"fromStep":{"stepId":"s"}}`}
	for i := range want {
		if bodies[i] != want[i] {
			t.Errorf("body[%d] = %s, want %s", i, bodies[i], want[i])
		}
	}
}

func TestRerunRun_Error(t *testing.T) {
	srv := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "rerun step not found"}]}`)
	_, err := newCloudClient(srv).RerunRun(context.Background(), testRunID1, &RerunFromStep{StepID: "nope"})
	requireErrContains(t, err, "rerun step not found")
}

func TestIsTerminalRunStatus(t *testing.T) {
	for _, s := range []string{"COMPLETED", "failed", "Cancelled", "SKIPPED"} {
		if !IsTerminalRunStatus(s) {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range []string{"QUEUED", "RUNNING", "PAUSED", ""} {
		if IsTerminalRunStatus(s) {
			t.Errorf("%s should not be terminal", s)
		}
	}
}

// Regression: dev servers v1.53/v1.54 report a sleeping run as COMPLETED with
// no endedAt from GET /v2/runs/{id}; that must not read as finished.
func TestGetRun_DevUnendedRunIsNotTerminal(t *testing.T) {
	const started = `"startedAt": "` + testTimeQueued + `"`
	const ended = `"endedAt": "` + testTimeQueued + `"`
	cases := map[string]struct{ body, want string }{
		"sleeping":       {`"status": "COMPLETED", ` + started, "RUNNING"},
		"retrying":       {`"status": "FAILED", ` + started, "RUNNING"},
		"not started":    {`"status": "COMPLETED"`, "QUEUED"},
		"really ended":   {`"status": "COMPLETED", ` + started + `, ` + ended, "COMPLETED"},
		"cancelled":      {`"status": "CANCELLED", ` + started + `, ` + ended, "CANCELLED"},
		"skipped":        {`"status": "SKIPPED"`, "SKIPPED"},
		"still running":  {`"status": "RUNNING", ` + started, "RUNNING"},
		"queued no time": {`"status": "QUEUED"`, "QUEUED"},
	}
	for name, tc := range cases {
		srv := newDevServer(t, map[string]v2Route{
			"GET /api/v2/runs/" + testRunID1: staticRoute(`{"data": {"id": "` + testRunID1 + `", ` + tc.body + `}}`),
		})
		run, err := newDevClient(srv).GetRun(context.Background(), testRunID1)
		if err != nil || run.Status != tc.want {
			t.Errorf("%s: status = %v, err = %v, want %s", name, run, err, tc.want)
		}
	}

	// Cloud responses are left as sent.
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Runs + "/" + testRunID1: staticRoute(`{"data": {"id": "` + testRunID1 + `", "status": "COMPLETED"}}`),
	})
	run, err := newCloudClient(srv).GetRun(context.Background(), testRunID1)
	if err != nil || run.Status != "COMPLETED" {
		t.Errorf("cloud status = %v, err = %v", run, err)
	}
}
