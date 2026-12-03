package inngest

import (
	"context"
	"net/http"
	"testing"
)

const (
	testV2App1 = `{"id": "` + testAppID1 + `", "name": "` + testMyApp + `", "method": "SERVE", "functionCount": 1,
		"latestSync": {"status": "success", "sdkLanguage": "js", "sdkVersion": "3.0.0", "url": "` + testAppURL + `"}}`
	testV2App2 = `{"id": "` + testAppID2 + `", "name": "Other App", "method": "CONNECT"}`
	testV2Fn1  = `{"id": "` + testFnID1 + `", "name": "` + testSendEmail + `", "slug": "` + testSlugSend + `", "isPaused": false,
		"triggers": [{"type": "EVENT", "value": "` + testEventName + `", "if": "event.data.ok"}],
		"failureHandler": {"slug": "on-fail", "name": "On Fail"},
		"configuration": {"retries": {"value": 4, "isDefault": true},
			"concurrency": [{"scope": "FUNCTION", "limit": {"value": 10, "isPlanLimit": true}, "key": "event.data.id"}],
			"singleton": {"mode": "SKIP", "key": "event.data.user"},
			"cancellations": [{"event": "user/deleted", "timeout": "1h", "condition": "a == b"}]},
		"app": {"id": "` + testAppID1 + `"}}`
	testV2Fn2  = `{"id": "` + testFnID2 + `", "name": "Other Fn", "slug": "other-fn", "app": {"id": "` + testAppID2 + `"}}`
	testV2Sync = `{"id": "sync-1", "appId": "` + testAppID1 + `", "status": "success", "url": "` + testAppURL + `",
		"sdkLanguage": "go", "createdAt": "` + testTimeQueued + `"}`
)

// twoPageApps serves apps across two cursor pages.
func twoPageApps(t *testing.T, r *http.Request) string {
	requireQuery(t, r, map[string][]string{"limit": {"100"}})
	if r.URL.Query().Get("cursor") == testCursor2 {
		return `{"data": [` + testV2App2 + `], "page": {"hasMore": false}}`
	}
	requireNoQuery(t, r, "cursor")
	return `{"data": [` + testV2App1 + `], "page": {"cursor": "` + testCursor2 + `", "hasMore": true}}`
}

func TestListApps_PaginatesAndArchived(t *testing.T) {
	srv, counter := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Apps: func(t *testing.T, r *http.Request) string {
			requireNoQuery(t, r, "archived")
			return twoPageApps(t, r)
		},
	})
	apps, err := newCloudClient(srv).ListApps(context.Background(), false)
	if err != nil {
		t.Fatalf("ListApps: %v", err)
	}
	if len(apps) != 2 || apps[0].ID != testAppID1 || apps[1].ID != testAppID2 {
		t.Fatalf("apps = %+v", apps)
	}
	if apps[0].LatestSync == nil || apps[0].LatestSync.SDKLanguage != "js" || apps[0].FunctionCount != 1 || apps[0].Method != "SERVE" {
		t.Errorf("app fields = %+v", apps[0])
	}
	if counter.count() != 2 {
		t.Errorf("requests = %d, want 2 pages", counter.count())
	}

	archSrv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Apps: func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"archived": {"true"}})
			return testEmptyListResp
		},
	})
	archived, err := newCloudClient(archSrv).ListApps(context.Background(), true)
	if err != nil || len(archived) != 0 || archived == nil {
		t.Errorf("ListApps(archived) = (%v, %v), want empty non-nil", archived, err)
	}
}

func TestListApps_Dev(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/apps": staticRoute(`{"data": [` + testV2App1 + `], "page": {"hasMore": false}}`),
	})
	apps, err := newDevClient(srv).ListApps(context.Background(), false)
	if err != nil || len(apps) != 1 || apps[0].Name != testMyApp {
		t.Fatalf("ListApps(dev) = (%+v, %v)", apps, err)
	}
}

func TestListApps_Error(t *testing.T) {
	srv := newErrorServer(t, http.StatusUnauthorized, testUnauthorized)
	if _, err := newCloudClient(srv).ListApps(context.Background(), false); !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestListApps_MaxPagesGuard(t *testing.T) {
	srv, counter := newV2Server(t, map[string]v2Route{"GET " + testPathV2Apps: alwaysMoreRoute(testV2App1)})
	apps, err := newCloudClient(srv).ListApps(context.Background(), false)
	if err != nil || len(apps) != maxListPages || counter.count() != maxListPages {
		t.Fatalf("got %d apps over %d requests (err %v), want %d", len(apps), counter.count(), err, maxListPages)
	}
}

func TestGetApp(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1: staticRoute(`{"data": ` + testV2App1 + `}`),
	})
	app, err := newCloudClient(srv).GetApp(context.Background(), testAppID1)
	if err != nil || app.Name != testMyApp {
		t.Fatalf("GetApp = (%+v, %v)", app, err)
	}

	missing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(missing).GetApp(context.Background(), "nope"); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestSyncApp(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST /v2/apps/" + testAppID1 + "/syncs": func(t *testing.T, r *http.Request) string {
			if body := decodeJSONBody(t, r); body["url"] != testAppURL || len(body) != 1 {
				t.Errorf("body = %v", body)
			}
			return `{"data": {"id": "sync-1", "appId": "` + testAppID1 + `", "status": "success"}}`
		},
	})
	result, err := newCloudClient(srv).SyncApp(context.Background(), testAppID1, testAppURL)
	if err != nil || result.Status != "success" || result.ID != "sync-1" {
		t.Fatalf("SyncApp = (%+v, %v)", result, err)
	}
}

func TestSyncApp_FailedSyncReturnsResult(t *testing.T) {
	body := `{"data": {"id": "sync-2", "appId": "` + testAppID1 + `", "status": "error", "error": {"code": "unreachable", "message": "could not reach app"}},
		"errors": [{"code": "app_sync_failed", "message": "sync failed"}]}`
	srv := newErrorServer(t, http.StatusUnprocessableEntity, body)
	result, err := newCloudClient(srv).SyncApp(context.Background(), testAppID1, testAppURL)
	if err == nil {
		t.Fatal("expected an error for a failed sync")
	}
	if result == nil || result.Status != "error" || result.Error == nil || result.Error.Code != "unreachable" {
		t.Fatalf("result = %+v", result)
	}

	plain := newErrorServer(t, http.StatusBadRequest, `{"errors": [{"code": "invalid_request", "message": "bad url"}]}`)
	result, err = newCloudClient(plain).SyncApp(context.Background(), testAppID1, "nope")
	if err == nil || result != nil {
		t.Fatalf("SyncApp = (%+v, %v), want error without result", result, err)
	}

	badData := newErrorServer(t, http.StatusUnprocessableEntity, `{"data": "not an object", "errors": [{"code": "x", "message": "y"}]}`)
	if result, err = newCloudClient(badData).SyncApp(context.Background(), testAppID1, testAppURL); err == nil || result != nil {
		t.Fatalf("SyncApp = (%+v, %v), want error without result", result, err)
	}
}

func TestListAppSyncs(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/syncs": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"limit": {"5"}, "cursor": {"c0"}})
			return `{"data": [` + testV2Sync + `], "page": {"cursor": "sync-1", "hasMore": true}}`
		},
	})
	syncs, page, err := newCloudClient(srv).ListAppSyncs(context.Background(), testAppID1, ListOptions{Limit: 5, Cursor: "c0"})
	if err != nil || len(syncs) != 1 || syncs[0].SDKLanguage != "go" || !page.HasMore || page.Cursor != "sync-1" {
		t.Fatalf("ListAppSyncs = (%+v, %+v, %v)", syncs, page, err)
	}

	empty := newErrorServer(t, http.StatusOK, `{"data": null}`)
	syncs, page, err = newCloudClient(empty).ListAppSyncs(context.Background(), testAppID1, ListOptions{})
	if err != nil || syncs == nil || len(syncs) != 0 || page.HasMore {
		t.Fatalf("empty ListAppSyncs = (%v, %+v, %v)", syncs, page, err)
	}

	failing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, _, err := newCloudClient(failing).ListAppSyncs(context.Background(), testAppID1, ListOptions{}); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestGetAppSync(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/apps/" + testAppID1 + "/syncs/sync-1": staticRoute(`{"data": ` + testV2Sync + `}`),
	})
	sync, err := newCloudClient(srv).GetAppSync(context.Background(), testAppID1, "sync-1")
	if err != nil || sync.ID != "sync-1" || sync.CreatedAt == nil {
		t.Fatalf("GetAppSync = (%+v, %v)", sync, err)
	}

	failing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(failing).GetAppSync(context.Background(), testAppID1, "x"); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}
