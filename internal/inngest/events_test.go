package inngest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testV2Event = `{"id": "` + testEventID1 + `", "name": "` + testEventName + `", "receivedAt": "` + testTimeQueued + `",
	"occurredAt": "` + testTimeQueued + `", "idempotencyKey": "evt-ext", "version": "v1", "source": {"id": "src", "name": "Webhook"},
	"payload": {"name": "` + testEventName + `", "data": {"userId": "1"}}}`

func TestSendEvent_RESTWithoutEventKey(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST " + testPathV2Events: func(t *testing.T, r *http.Request) string {
			body := decodeJSONBody(t, r)
			if body["name"] != testEventName || body["id"] != "idem-1" || body["ts"] != float64(1756720800000) {
				t.Errorf("body = %v", body)
			}
			if u, ok := body["user"].(map[string]any); !ok || u["id"] != "u1" {
				t.Errorf("user = %v", body["user"])
			}
			if _, ok := body["v"]; ok {
				t.Error("v must never be sent to the REST API")
			}
			return `{"data": {"eventId": "` + testEventID1 + `"}}`
		},
	})
	ids, err := newCloudClient(srv).SendEvent(context.Background(), EventInput{
		Name: testEventName, Data: map[string]any{"userId": "1"}, ID: "idem-1", TS: 1756720800000, User: map[string]any{"id": "u1"},
	})
	if err != nil || len(ids) != 1 || ids[0] != testEventID1 {
		t.Fatalf("SendEvent = (%v, %v)", ids, err)
	}
}

func TestSendEvent_RESTMinimalBody(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"POST " + testPathV2Events: func(t *testing.T, r *http.Request) string {
			if body := decodeJSONBody(t, r); len(body) != 2 {
				t.Errorf("body = %v, want only name and data", body)
			}
			return `{"data": {"eventId": "e"}}`
		},
	})
	if _, err := newCloudClient(srv).SendEvent(context.Background(), EventInput{Name: testEventName, Data: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
}

func TestSendEvent_RESTRejectsVersionAndErrors(t *testing.T) {
	srv := newUnusedServer(t)
	_, err := newCloudClient(srv).SendEvent(context.Background(), EventInput{Name: testEventName, Version: "v2"})
	requireErrContains(t, err, "event key")

	failing := newErrorServer(t, http.StatusUnauthorized, testUnauthorized)
	if _, err := newCloudClient(failing).SendEvent(context.Background(), EventInput{Name: testEventName}); !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestSendEvent_EventAPI(t *testing.T) {
	var gotAuth, gotSeed, gotEnv string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotSeed = r.Header.Get("x-inngest-event-id-seed")
		gotEnv = r.Header.Get("X-Inngest-Env")
		if r.URL.Path != "/e/evtkey-123" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if body := decodeJSONBody(t, r); body["name"] != testEventName || body["v"] != "2024-01-01" {
			t.Errorf("body = %v", body)
		}
		writeJSON(w, http.StatusOK, `{"ids": ["`+testEventID1+`"], "status": 200}`)
	}))
	defer srv.Close()

	client := NewClient(ClientOptions{EventAPIBaseURL: srv.URL + "/", EventKey: "evtkey-123", SigningKey: testAPIKey, Env: "staging"})
	ids, err := client.SendEvent(context.Background(), EventInput{Name: testEventName, Data: map[string]any{}, Version: "2024-01-01"})
	if err != nil || len(ids) != 1 {
		t.Fatalf("SendEvent = (%v, %v)", ids, err)
	}
	if gotAuth != "" {
		t.Error("event API request must not carry the signing key")
	}
	if gotEnv != "staging" {
		t.Errorf("X-Inngest-Env = %q", gotEnv)
	}
	requireSeed(t, gotSeed)
}

func TestEventAPI_PlaintextCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/e/test-key" {
			t.Error("loopback request did not use the configured event key")
		}
		writeJSON(w, http.StatusOK, `{"ids": ["`+testEventID1+`"]}`)
	}))
	t.Cleanup(srv.Close)

	for _, tt := range []struct {
		name string
		send func(*Client) ([]string, error)
	}{
		{"single", func(c *Client) ([]string, error) {
			return c.SendEvent(context.Background(), EventInput{Name: testEventName})
		}},
		{"batch", func(c *Client) ([]string, error) {
			return c.SendEvents(context.Background(), []json.RawMessage{json.RawMessage(`{"name":"` + testEventName + `"}`)})
		}},
	} {
		t.Run(tt.name+"/non-loopback", func(t *testing.T) {
			c := NewClient(ClientOptions{EventAPIBaseURL: "http://events.example.com", EventKey: "test-key"})
			c.httpClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("plaintext request reached the HTTP transport")
				return nil, nil
			})
			if _, err := tt.send(c); !errors.Is(err, ErrPlaintextCredentials) {
				t.Fatalf("err = %v, want ErrPlaintextCredentials", err)
			}
		})
		t.Run(tt.name+"/loopback", func(t *testing.T) {
			c := NewClient(ClientOptions{EventAPIBaseURL: srv.URL, EventKey: "test-key"})
			if ids, err := tt.send(c); err != nil || len(ids) != 1 || ids[0] != testEventID1 {
				t.Fatalf("send = (%v, %v), want one event ID", ids, err)
			}
		})
	}
}

// requireSeed asserts the "<unix millis>,<base64 of 10 bytes>" seed format.
func requireSeed(t *testing.T, seed string) {
	t.Helper()
	millis, entropy, ok := strings.Cut(seed, ",")
	if !ok {
		t.Fatalf("seed = %q, want millis,entropy", seed)
	}
	ms, err := strconv.ParseInt(millis, 10, 64)
	if err != nil || time.Since(time.UnixMilli(ms)) > time.Minute {
		t.Errorf("seed millis = %q", millis)
	}
	if raw, err := base64.StdEncoding.DecodeString(entropy); err != nil || len(raw) != 10 {
		t.Errorf("seed entropy = %q (%d bytes, %v)", entropy, len(raw), err)
	}
}

func TestSendEvent_EventAPIRetriesSeededServerErrors(t *testing.T) {
	var calls atomic.Int32
	seeds := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seeds <- r.Header.Get("x-inngest-event-id-seed")
		if calls.Add(1) == 1 {
			writeJSON(w, http.StatusBadGateway, `{"error": "upstream"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"ids": ["`+testEventID1+`"]}`)
	}))
	defer srv.Close()

	ids, err := newDevClient(srv).SendEvent(context.Background(), EventInput{Name: testEventName})
	if err != nil || len(ids) != 1 || calls.Load() != 2 {
		t.Fatalf("SendEvent = (%v, %v) after %d calls", ids, err, calls.Load())
	}
	if first, second := <-seeds, <-seeds; first != second {
		t.Errorf("retry must reuse the seed: %q vs %q", first, second)
	}
}

func TestSendEvent_EventAPIErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
		auth   bool
	}{
		{"error message", http.StatusBadRequest, `{"error": "bad event"}`, "bad event", false},
		{"rejected key", http.StatusUnauthorized, `{"error": "Event key not found"}`, "Event key not found", true},
		{"non-JSON error", http.StatusBadRequest, `nope`, "nope", false},
		{"invalid json", http.StatusOK, `not json`, "unmarshal", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newErrorServer(t, tt.status, tt.body)
			// Dev mode without an event key falls back to the "test" key.
			_, err := newDevClient(srv).SendEvent(context.Background(), EventInput{Name: testEventName})
			requireErrContains(t, err, tt.want)
			if IsAuthError(err) != tt.auth {
				t.Errorf("IsAuthError = %v, want %v", IsAuthError(err), tt.auth)
			}
		})
	}
}

func TestSendEvent_EventAPITransportAndMarshalErrors(t *testing.T) {
	closed := newClosedServer(t)
	c := NewClient(ClientOptions{EventAPIBaseURL: closed.URL, EventKey: "k"})
	if _, err := c.SendEvent(context.Background(), EventInput{Name: testEventName}); err == nil {
		t.Fatal("expected a transport error")
	}
	if _, err := c.SendEvent(context.Background(), EventInput{Name: testEventName, Data: make(chan int)}); err == nil {
		t.Fatal("expected a marshal error")
	}
	bad := NewClient(ClientOptions{EventAPIBaseURL: testInvalidURL, EventKey: "k"})
	if _, err := bad.SendEvent(context.Background(), EventInput{Name: testEventName}); err == nil {
		t.Fatal("expected a request construction error")
	}
}

func TestSendEvent_EventAPIReadBodyError(t *testing.T) {
	srv := newErrorServer(t, http.StatusOK, `{"ids": []}`)
	c := newDevClient(srv)
	c.httpClient.Transport = &errBodyTransport{wrapped: http.DefaultTransport}
	_, err := c.SendEvent(context.Background(), EventInput{Name: testEventName})
	requireErrContains(t, err, "read send event response")
}

func TestSendEvents_Batch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 2 {
			t.Errorf("batch body = %v (%v)", body, err)
		}
		writeJSON(w, http.StatusOK, `{"ids": ["a", "b"]}`)
	}))
	defer srv.Close()

	events := []json.RawMessage{json.RawMessage(`{"name":"a"}`), json.RawMessage(`{"name":"b"}`)}
	ids, err := newDevClient(srv).SendEvents(context.Background(), events)
	if err != nil || len(ids) != 2 {
		t.Fatalf("SendEvents = (%v, %v)", ids, err)
	}
}

func TestSendEvents_Validation(t *testing.T) {
	srv := newUnusedServer(t)
	if _, err := newCloudClient(srv).SendEvents(context.Background(), []json.RawMessage{json.RawMessage(`{}`)}); !errors.Is(err, ErrBatchNeedsEventKey) {
		t.Errorf("no event key err = %v", err)
	}
	dev := newDevClient(srv)
	if _, err := dev.SendEvents(context.Background(), nil); err == nil {
		t.Error("empty batch must fail")
	}
	big := []json.RawMessage{json.RawMessage(`"` + strings.Repeat("x", MaxBatchBytes) + `"`)}
	requireErrContains(t, func() error { _, err := dev.SendEvents(context.Background(), big); return err }(), "bytes")
	if _, err := dev.SendEvents(context.Background(), []json.RawMessage{json.RawMessage(`{bad`)}); err == nil {
		t.Error("invalid raw JSON must fail to marshal")
	}
}

func TestEventIDSeed(t *testing.T) {
	requireSeed(t, eventIDSeed())
	if first, second := eventIDSeed(), eventIDSeed(); first == second {
		t.Error("seeds must be random")
	}
}

func TestGetEventRuns(t *testing.T) {
	srv, counter := newV2Server(t, map[string]v2Route{
		"GET /v2/events/" + testEventID1 + "/runs": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"include": {"output"}, "limit": {"40"}})
			requireNoQuery(t, r, "includeOutput")
			if r.URL.Query().Get("cursor") == testCursor2 {
				return `{"data": [], "page": {"hasMore": false}}`
			}
			return `{"data": [` + testV2Run + `], "page": {"cursor": "` + testCursor2 + `", "hasMore": true}}`
		},
	})
	runs, err := newCloudClient(srv).GetEventRuns(context.Background(), testEventID1)
	if err != nil || len(runs) != 1 || runs[0].FunctionID != testFnID1 || counter.count() != 2 {
		t.Fatalf("GetEventRuns = (%+v, %v) over %d requests", runs, err, counter.count())
	}

	failing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(failing).GetEventRuns(context.Background(), "x"); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestListEventsOptions_Query(t *testing.T) {
	until := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	opts := ListEventsOptions{
		Names: []string{"a", "b"}, From: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Until: &until,
		IncludePayload: true, Limit: 5, Cursor: "c1",
	}
	r, _ := http.NewRequest(http.MethodGet, "http://x/?"+opts.query().Encode(), nil)
	requireQuery(t, r, map[string][]string{
		"name": {"a", "b"}, "from": {"2026-09-01T00:00:00Z"}, "until": {"2026-09-02T00:00:00Z"},
		"include": {"payload"}, "limit": {"5"}, "cursor": {"c1"},
	})
	if q := (ListEventsOptions{}).query(); len(q) != 0 {
		t.Errorf("zero options query = %v", q)
	}
}

func TestListEvents(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET " + testPathV2Events: func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"name": {testEventName}, "limit": {"10"}})
			return `{"data": [` + testV2Event + `], "page": {"cursor": "` + testEventID1 + `", "hasMore": true}}`
		},
	})
	events, page, err := newCloudClient(srv).ListEvents(context.Background(), ListEventsOptions{Names: []string{testEventName}, Limit: 10})
	if err != nil || len(events) != 1 || !page.HasMore || page.Cursor != testEventID1 {
		t.Fatalf("ListEvents = (%+v, %+v, %v)", events, page, err)
	}
	e := events[0]
	if e.ID != testEventID1 || e.IdempotencyKey != "evt-ext" || e.Source.Name != "Webhook" || e.ReceivedAt == nil || len(e.Payload) == 0 {
		t.Errorf("event = %+v", e)
	}

	failing := newErrorServer(t, http.StatusUnauthorized, testUnauthorized)
	if _, _, err := newCloudClient(failing).ListEvents(context.Background(), ListEventsOptions{}); !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestListEvents_Dev(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/events": staticRoute(`{"data": [` + testV2Event + `], "page": {"hasMore": false}}`),
	})
	events, _, err := newDevClient(srv).ListEvents(context.Background(), ListEventsOptions{})
	if err != nil || len(events) != 1 {
		t.Fatalf("ListEvents(dev) = (%+v, %v)", events, err)
	}
}

func TestGetEvent(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/events/" + testEventID1: func(t *testing.T, r *http.Request) string {
			if r.URL.Query().Get("include") == "payload" {
				return `{"data": ` + testV2Event + `}`
			}
			return `{"data": {"id": "` + testEventID1 + `", "name": "` + testEventName + `"}}`
		},
	})
	c := newCloudClient(srv)
	withPayload, err := c.GetEvent(context.Background(), testEventID1, true)
	if err != nil || len(withPayload.Payload) == 0 {
		t.Fatalf("GetEvent(payload) = (%+v, %v)", withPayload, err)
	}
	bare, err := c.GetEvent(context.Background(), testEventID1, false)
	if err != nil || bare.Payload != nil {
		t.Fatalf("GetEvent = (%+v, %v)", bare, err)
	}

	missing := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	if _, err := newCloudClient(missing).GetEvent(context.Background(), "x", false); !IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestListEventSchemas(t *testing.T) {
	srv, _ := newV2Server(t, map[string]v2Route{
		"GET /v2/insights/events/schemas": staticRoute(`{"data": [{"name": "a", "schema": {"type": "object"}}], "page": {"hasMore": false}}`),
	})
	schemas, err := newCloudClient(srv).ListEventSchemas(context.Background())
	if err != nil || len(schemas) != 1 || string(schemas[0].Schema) != `{"type": "object"}` {
		t.Fatalf("ListEventSchemas = (%+v, %v)", schemas, err)
	}

	failing := newErrorServer(t, http.StatusForbidden, testUnauthorized)
	if _, err := newCloudClient(failing).ListEventSchemas(context.Background()); !IsAuthError(err) {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestListEventSchemas_DevDerivesNames(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/events": func(t *testing.T, r *http.Request) string {
			requireQuery(t, r, map[string][]string{"limit": {"50"}})
			if r.URL.Query().Get("from") == "" {
				t.Error("dev event types must scan a bounded window")
			}
			if r.URL.Query().Get("cursor") == testCursor2 {
				return `{"data": [{"id": "3", "name": "a/one"}], "page": {"hasMore": false}}`
			}
			return `{"data": [{"id": "1", "name": "b/two"}, {"id": "2", "name": "a/one"}], "page": {"cursor": "` + testCursor2 + `", "hasMore": true}}`
		},
	})
	schemas, err := newDevClient(srv).ListEventSchemas(context.Background())
	if err != nil || len(schemas) != 2 || schemas[0].Name != "a/one" || schemas[1].Name != "b/two" {
		t.Fatalf("dev schemas = (%+v, %v)", schemas, err)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusInternalServerError, testServerErrorResp)
	}))
	defer failing.Close()
	if _, err := newDevClient(failing).ListEventSchemas(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestListEventSchemas_DevStopsAtPageCap(t *testing.T) {
	var calls atomic.Int32
	srv := newDevServer(t, map[string]v2Route{
		"GET /api/v2/events": func(*testing.T, *http.Request) string {
			calls.Add(1)
			return `{"data": [{"id": "1", "name": "a"}], "page": {"cursor": "c", "hasMore": true}}`
		},
	})
	if _, err := newDevClient(srv).ListEventSchemas(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != devEventTypePages {
		t.Errorf("calls = %d, want %d", calls.Load(), devEventTypePages)
	}
}
