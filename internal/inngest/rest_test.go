package inngest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestV1Do_DecodesDataEnvelope(t *testing.T) {
	wantAuth := "Bearer " + bearerToken(testSigningKey)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireRequest(t, r, http.MethodPost, "/v1/things", wantAuth)
		requireQuery(t, r, map[string][]string{"q": {"1"}})
		if r.Header.Get("Content-Type") != testApplicationJSON {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		if body := decodeJSONBody(t, r); body["a"] != "b" {
			t.Errorf("body = %v", body)
		}
		writeJSON(w, http.StatusOK, `{"data": {"ok": true}, "metadata": {}}`)
	}))
	defer srv.Close()

	var out struct {
		OK bool `json:"ok"`
	}
	err := signingKeyClient(srv).v1Do(context.Background(), http.MethodPost, "things", map[string][]string{"q": {"1"}}, map[string]string{"a": "b"}, &out)
	if err != nil || !out.OK {
		t.Fatalf("v1Do = (%+v, %v)", out, err)
	}
}

func TestV1Do_NilOutAndNullData(t *testing.T) {
	srv := newErrorServer(t, http.StatusOK, `{"data": null}`)
	c := signingKeyClient(srv)
	if err := c.v1Do(context.Background(), http.MethodDelete, "x", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := c.v1Do(context.Background(), http.MethodGet, "x", nil, nil, &out); err != nil || out != nil {
		t.Fatalf("null data = (%v, %v)", out, err)
	}
}

func TestV1Do_Errors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"v1 error body", http.StatusNotFound, `{"error": "No signal found", "status": 404}`, "No signal found"},
		{"non-JSON error", http.StatusBadGateway, `<html>bad gateway</html>`, "bad gateway"},
		{"invalid envelope", http.StatusOK, `{not json`, "decode"},
		{"invalid data", http.StatusOK, `{"data": "string"}`, "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newErrorServer(t, tt.status, tt.body)
			var out map[string]any
			err := signingKeyClient(srv).v1Do(context.Background(), http.MethodGet, "x", nil, nil, &out)
			requireErrContains(t, err, tt.want)
		})
	}

	srv := newErrorServer(t, http.StatusNotFound, `{"code":"signal_not_found","error":"No signal found","data":{"signal":"x"},"status":404}`)
	err := signingKeyClient(srv).v1Do(context.Background(), http.MethodGet, "x", nil, nil, nil)
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.StatusCode != http.StatusNotFound || apiErr.Code != "signal_not_found" ||
		apiErr.Message != "No signal found" || string(apiErr.Data) != `{"signal":"x"}` {
		t.Fatalf("err = %#v, want APIError 404 with signal_not_found and signal data", apiErr)
	}
}

func TestV1Do_RequiresSigningKey(t *testing.T) {
	srv := newUnusedServer(t)
	err := newCloudClient(srv).v1Do(context.Background(), http.MethodGet, "x", nil, nil, nil)
	if !errors.Is(err, ErrV1NeedsSigningKey) {
		t.Fatalf("API key on v1: err = %v", err)
	}

	// An explicit v1 signing key wins over an API key credential.
	ok := newErrorServer(t, http.StatusOK, `{"data": {}}`)
	c := NewClient(ClientOptions{APIBaseURL: ok.URL, SigningKey: testAPIKey, V1SigningKey: testSigningKey})
	if err := c.v1Do(context.Background(), http.MethodGet, "x", nil, nil, nil); err != nil {
		t.Fatalf("v1 signing key: %v", err)
	}
}

func TestV1Do_DevModeNeedsNoKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireRequest(t, r, http.MethodGet, "/v1/cancellations", "")
		writeJSON(w, http.StatusOK, `{"data": []}`)
	}))
	defer srv.Close()
	if err := newDevClient(srv).v1Do(context.Background(), http.MethodGet, "cancellations", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestV1Do_RequestFailures(t *testing.T) {
	c := NewClient(ClientOptions{APIBaseURL: testInvalidURL, SigningKey: testSigningKey})
	requireErrContains(t, c.v1Do(context.Background(), http.MethodGet, "x", nil, nil, nil), "create GET")
	requireErrContains(t, c.v1Do(context.Background(), http.MethodPost, "x", nil, make(chan int), nil), "encode POST")

	closed := newClosedServer(t)
	requireErrContains(t, signingKeyClient(closed).v1Do(context.Background(), http.MethodPost, "x", nil, nil, nil), "POST x")

	srv := newErrorServer(t, http.StatusOK, `{}`)
	rc := signingKeyClient(srv)
	rc.httpClient.Transport = &errBodyTransport{wrapped: http.DefaultTransport}
	requireErrContains(t, rc.v1Do(context.Background(), http.MethodGet, "x", nil, nil, nil), "read GET")
}

func TestIsSigningKey(t *testing.T) {
	for _, k := range []string{testSigningKey, "signkey-prod-zz", "abcd"} {
		if !IsSigningKey(k) {
			t.Errorf("%q should be a signing key", k)
		}
	}
	for _, k := range []string{"", "abc", testAPIKey, "zz"} {
		if IsSigningKey(k) {
			t.Errorf("%q should not be a signing key", k)
		}
	}
}
