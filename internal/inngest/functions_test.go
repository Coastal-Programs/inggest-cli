package inngest

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// cloudFunctionsRoutes stubs apps + per-app functions for cloud ListFunctions.
func cloudFunctionsRoutes() map[string]v2Route {
	return map[string]v2Route{
		"GET " + testPathV2Apps:                                  twoPageApps,
		"GET /v2/apps/" + testAppID1 + "/functions":              staticRoute(`{"data": [` + testV2Fn1 + `], "page": {"hasMore": false}}`),
		"GET /v2/apps/" + testAppID2 + "/functions":              staticRoute(`{"data": [` + testV2Fn2 + `], "page": {"hasMore": false}}`),
		"GET /v2/apps/" + testAppID1 + "/functions/" + testFnID1: staticRoute(`{"data": ` + testV2Fn1 + `}`),
	}
}

func TestListFunctions_CloudAttachesApp(t *testing.T) {
	srv, _ := newV2Server(t, cloudFunctionsRoutes())
	fns, err := newCloudClient(srv).ListFunctions(context.Background())
	if err != nil {
		t.Fatalf("ListFunctions: %v", err)
	}
	if len(fns) != 2 {
		t.Fatalf("got %d functions, want 2", len(fns))
	}
	fn := fns[0]
	if fn.Slug != testSlugSend || fn.App == nil || fn.App.Name != testMyApp {
		t.Errorf("fn = %+v app = %+v, want full app attached", fn, fn.App)
	}
	if len(fn.Triggers) != 1 || fn.Triggers[0].Condition != "event.data.ok" {
		t.Errorf("triggers = %+v, want condition decoded from \"if\"", fn.Triggers)
	}
	cfg := fn.Configuration
	if cfg == nil || cfg.Retries.Value != 4 || cfg.Concurrency[0].Limit.Value != 10 || !cfg.Concurrency[0].Limit.IsPlanLimit ||
		cfg.Singleton == nil || cfg.Singleton.Mode != "SKIP" || len(cfg.Cancellations) != 1 || cfg.Cancellations[0].Timeout != "1h" {
		t.Errorf("configuration = %+v", cfg)
	}
	if fn.FailureHandler == nil || fn.FailureHandler.Slug != "on-fail" {
		t.Errorf("failureHandler = %+v", fn.FailureHandler)
	}
	if fns[1].App.Name != "Other App" {
		t.Errorf("second fn app = %+v", fns[1].App)
	}
}

func TestListAppFunctions_Paginates(t *testing.T) {
	srv, counter := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/functions": func(t *testing.T, r *http.Request) string {
			if r.URL.Query().Get("cursor") == testCursor2 {
				return `{"data": [` + testV2Fn2 + `], "page": {"hasMore": false}}`
			}
			return `{"data": [` + testV2Fn1 + `], "page": {"cursor": "` + testCursor2 + `", "hasMore": true}}`
		},
	})
	fns, err := newCloudClient(srv).ListAppFunctions(context.Background(), testAppID1)
	if err != nil || len(fns) != 2 || counter.count() != 2 {
		t.Fatalf("ListAppFunctions = (%d fns, %v) over %d requests", len(fns), err, counter.count())
	}
}

func TestGetFunction(t *testing.T) {
	srv, _ := newV2Server(t, cloudFunctionsRoutes())
	client := newCloudClient(srv)

	bySlug, err := client.GetFunction(context.Background(), testSlugSend)
	if err != nil || bySlug.ID != testFnID1 {
		t.Errorf("by slug = (%+v, %v)", bySlug, err)
	}
	byID, err := client.GetFunction(context.Background(), testFnID2)
	if err != nil || byID.Slug != "other-fn" {
		t.Errorf("by id = (%+v, %v)", byID, err)
	}
	if _, err := client.GetFunction(context.Background(), "nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("unknown function error = %v", err)
	}
}

func TestListFunctions_CloudError(t *testing.T) {
	srv := newErrorServer(t, http.StatusForbidden, testUnauthorized)
	if _, err := newCloudClient(srv).ListFunctions(context.Background()); !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestInvokeFunction_Cloud(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/invoke": func(t *testing.T, r *http.Request) string {
			body := decodeJSONBody(t, r)
			data, _ := body["data"].(map[string]any)
			if data["hello"] != "world" {
				t.Errorf("data = %v", body["data"])
			}
			if body["idempotencyKey"] != "k1" {
				t.Errorf("idempotencyKey = %v", body["idempotencyKey"])
			}
			return `{"data": {"runId": "` + testRunID1 + `", "queuedAt": "` + testTimeQueued + `"}}`
		},
	})
	res, err := newCloudClient(srv).InvokeFunction(context.Background(), testAppID1, testFnID1, map[string]any{"hello": "world"}, "k1")
	if err != nil || res.RunID != testRunID1 || res.QueuedAt == nil {
		t.Fatalf("InvokeFunction = (%+v, %v)", res, err)
	}
}

func TestInvokeFunction_CloudDefaults(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/invoke": func(t *testing.T, r *http.Request) string {
			body := decodeJSONBody(t, r)
			if data, ok := body["data"].(map[string]any); !ok || len(data) != 0 {
				t.Errorf("nil data should be sent as {}, got %v", body["data"])
			}
			if _, ok := body["idempotencyKey"]; ok {
				t.Error("idempotencyKey should be omitted when empty")
			}
			return `{"data": {"runId": "` + testRunID1 + `"}}`
		},
	})
	if _, err := newCloudClient(srv).InvokeFunction(context.Background(), testAppID1, testFnID1, nil, ""); err != nil {
		t.Fatal(err)
	}
}

// TestListAppFunctions_MaxPagesGuard proves the per-app cursor loop is bounded.
func TestListAppFunctions_MaxPagesGuard(t *testing.T) {
	srv, counter := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/functions": alwaysMoreRoute(testV2Fn1),
	})

	fns, err := newCloudClient(srv).ListAppFunctions(context.Background(), testAppID1)
	if err != nil {
		t.Fatalf("ListAppFunctions returned error: %v", err)
	}

	if got := counter.count(); got != maxListPages {
		t.Errorf("request count = %d, want the maxListPages cap of %d", got, maxListPages)
	}
	if len(fns) != maxListPages {
		t.Errorf("collected %d functions, want %d (one per page)", len(fns), maxListPages)
	}
}

// TestListAppFunctions_Error covers the per-app request failure branch, which
// must name the app whose listing failed.
func TestListAppFunctions_Error(t *testing.T) {
	srv := newErrorServer(t, http.StatusInternalServerError, testServerErrorResp)

	_, err := newCloudClient(srv).ListAppFunctions(context.Background(), testAppID1)
	requireErrContains(t, err, "list functions for app "+testAppID1)
}

// TestListFunctions_AppListingError covers the branch where the initial app
// listing fails, so no per-app request is ever made.
func TestListFunctions_AppListingError(t *testing.T) {
	srv := newErrorServer(t, http.StatusInternalServerError, testServerErrorResp)

	_, err := newCloudClient(srv).ListFunctions(context.Background())
	requireErrContains(t, err, "list apps")
}

// TestGetFunction_ListError covers GetFunction's propagation of a failed
// underlying listing.
func TestGetFunction_ListError(t *testing.T) {
	srv := newErrorServer(t, http.StatusInternalServerError, testServerErrorResp)

	_, err := newCloudClient(srv).GetFunction(context.Background(), "my-func")
	requireErrContains(t, err, "list apps")
}

// TestInvokeFunction_Error covers the failed-invoke branch.
func TestInvokeFunction_Error(t *testing.T) {
	srv := newErrorServer(t, http.StatusInternalServerError, testServerErrorResp)

	_, err := newCloudClient(srv).InvokeFunction(context.Background(), testAppID1, testFnID1, nil, "")
	requireErrContains(t, err, "invoke function "+testFnID1)
}

// TestListFunctions_PerAppError covers the branch where the app listing
// succeeds but a per-app function listing fails, so the whole call fails
// rather than silently returning the functions of the apps that did work.
func TestListFunctions_PerAppError(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Apps: staticRoute(`{"data": [` + testV2App1 + `], "page": {"hasMore": false}}`),
		// Malformed JSON: the per-app request is answered, but decoding fails.
		"GET /v2/apps/" + testAppID1 + "/functions": staticRoute(`{"data": [`),
	})

	_, err := newCloudClient(srv).ListFunctions(context.Background())
	requireErrContains(t, err, "list functions for app "+testAppID1)
}

func TestListFunctions_Dev(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/apps": staticRoute(`{"data": [` + testV2App1 + `], "page": {"hasMore": false}}`),
		"GET /api/v2/apps/" + testAppID1 + "/functions": staticRoute(`{"data": [` + testV2Fn1 + `], "page": {"hasMore": false}}`),
	})
	fns, err := newDevClient(srv).ListFunctions(context.Background())
	if err != nil || len(fns) != 1 || fns[0].Triggers[0].Condition != "event.data.ok" || fns[0].App.Name != testMyApp {
		t.Fatalf("ListFunctions(dev) = (%+v, %v)", fns, err)
	}
}

func TestGetFunction_LegacyAppPrefixedSlug(t *testing.T) {
	srv, _ := newV2Server(t, cloudFunctionsRoutes())
	fn, err := newCloudClient(srv).GetFunction(context.Background(), testAppID1+"-"+testFnID1)
	if err != nil || fn.ID != testFnID1 {
		t.Fatalf("GetFunction = (%+v, %v)", fn, err)
	}
	if _, err := newCloudClient(srv).GetFunction(context.Background(), "nope"); !IsNotFound(err) {
		t.Errorf("unknown function should be a 404 APIError, got %v", err)
	}
}

func TestMatchesFunction(t *testing.T) {
	fn := Function{ID: "f", Slug: "app-f", App: &App{ID: "app"}}
	for _, ref := range []string{"f", "app-f"} {
		if !MatchesFunction(fn, ref) {
			t.Errorf("%q should match", ref)
		}
	}
	if MatchesFunction(Function{ID: "f"}, "app-f") || MatchesFunction(fn, "g") {
		t.Error("unexpected match")
	}
}

func TestGetAppFunction(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/functions/" + testAppID1 + "-" + testFnID1: staticRoute(`{"data": {"id": "` + testFnID1 + `", "slug": "` + testSlugSend + `"}}`),
	})
	c := newCloudClient(srv)
	fn, err := c.GetAppFunction(context.Background(), testAppID1, testAppID1+"-"+testFnID1)
	if err != nil || fn.ID != testFnID1 || fn.App == nil || fn.App.ID != testAppID1 {
		t.Fatalf("GetAppFunction = (%+v, %v)", fn, err)
	}

	withApp, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/functions/" + testFnID1: staticRoute(`{"data": ` + testV2Fn1 + `}`),
	})
	fn, err = newCloudClient(withApp).GetAppFunction(context.Background(), testAppID1, testFnID1)
	if err != nil || fn.App.ID != testAppID1 {
		t.Fatalf("GetAppFunction = (%+v, %v)", fn, err)
	}

	missing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(missing).GetAppFunction(context.Background(), testAppID1, "x"); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestInvokeFunction_DuplicateReturnsEarlierRun(t *testing.T) {
	srv := newErrorServer(t, http.StatusConflict,
		`{"data": {"runId": "`+testRunID2+`"}, "errors": [{"code": "idempotency_conflict", "message": "duplicate"}]}`)
	res, err := newCloudClient(srv).InvokeFunction(context.Background(), testAppID1, testFnID1, nil, "k1")
	if err != nil || res.RunID != testRunID2 || !res.Duplicate {
		t.Fatalf("InvokeFunction = (%+v, %v), want the earlier run marked duplicate", res, err)
	}

	noRun := newErrorServer(t, http.StatusConflict, `{"data": {}, "errors": [{"code": "idempotency_conflict", "message": "duplicate"}]}`)
	if _, err := newCloudClient(noRun).InvokeFunction(context.Background(), testAppID1, testFnID1, nil, "k1"); err == nil {
		t.Fatal("a 409 without a run ID must stay an error")
	}
}

func TestInvokeFunction_Dev(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"POST /api/v2/apps/" + testAppID1 + "/functions/" + testFnID1 + "/invoke": staticRoute(`{"data": {"runId": "` + testRunID1 + `"}}`),
	})
	res, err := newDevClient(srv).InvokeFunction(context.Background(), testAppID1, testFnID1, map[string]any{"a": 1}, "")
	if err != nil || res.RunID != testRunID1 {
		t.Fatalf("InvokeFunction(dev) = (%+v, %v)", res, err)
	}
}
