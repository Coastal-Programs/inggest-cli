package commands

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

const (
	apiTestKey  = "ak-api-test-12345678"
	apiRunsBody = `{"data":[{"id":"r1"}],"page":{"hasMore":false}}`
	apiEvent    = `{"name":"user.signup","data":{"id":1}}`
)

// apiSetup points the CLI at srvURL with an API key credential.
func apiSetup(t *testing.T, srvURL string) {
	t.Helper()
	setupCloudState(t, srvURL)
	state.Config = &config.Config{APIKey: apiTestKey}
}

// apiExec runs "inngest api" and returns what it wrote to the command's output.
func apiExec(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewAPICmd()
	stdout, err := runCmd(t, cmd, args...)
	if stdout != "" {
		t.Errorf("api must write to the command output, not os.Stdout: %q", stdout)
	}
	return cmd.OutOrStdout().(*bytes.Buffer).String(), err
}

func TestAPI_GetPrettyPrintsAndRaw(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/runs": jsonOK(apiRunsBody + "\n")})
	apiSetup(t, srv.URL)

	got, err := apiExec(t, "/v2/runs?limit=1")
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"data\": [\n    {\n      \"id\": \"r1\"\n    }\n  ],\n  \"page\": {\n    \"hasMore\": false\n  }\n}\n"
	if got != want {
		t.Errorf("pretty output = %q, want %q", got, want)
	}
	req := rec.last(t)
	if req.Method != http.MethodGet || req.Body != "" || req.Auth != "Bearer "+apiTestKey || strings.Join(req.Query["limit"], ",") != "1" {
		t.Errorf("request = %+v", req)
	}

	got, err = apiExec(t, "v2/runs", "--raw")
	if err != nil || got != apiRunsBody+"\n" {
		t.Errorf("--raw output = %q (%v)", got, err)
	}
	if rec.last(t).Path != "/v2/runs" {
		t.Errorf("a path without a leading slash must be relative: %s", rec.last(t).Path)
	}
}

func TestAPI_NonJSONAndEmptyResponses(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v1/text": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello\n\n"))
		},
		"DELETE /v2/thing": jsonStatus(http.StatusNoContent, ""),
	})
	apiSetup(t, srv.URL)
	state.Config.SigningKey = testSigningKey

	if got, err := apiExec(t, "/v1/text", "-X", "POST"); err != nil || got != "hello\n" {
		t.Errorf("text output = %q (%v)", got, err)
	}
	if got, err := apiExec(t, "/v2/thing", "-X", "DELETE"); err != nil || got != "" {
		t.Errorf("empty output = %q (%v)", got, err)
	}
}

func TestAPI_MethodIsCaseInsensitive(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/thing": jsonOK(`{}`)})
	apiSetup(t, srv.URL)

	for _, method := range []string{"get", "Post", "put", "patch", "delete"} {
		if _, err := apiExec(t, "/v2/thing", "--method", method); err != nil {
			t.Fatalf("-X %s: %v", method, err)
		}
		if got := rec.last(t).Method; got != strings.ToUpper(method) {
			t.Errorf("-X %s sent %s", method, got)
		}
	}
}

func TestAPI_InvalidMethod(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	apiSetup(t, srv.URL)

	for _, method := range []string{"HEAD", "options", "bogus"} {
		_, err := apiExec(t, "/v2/runs", "-X", method)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "invalid --method")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid methods must not send requests, got %d", n)
	}
}

func TestAPI_BodySources(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/events": jsonOK(`{"data":{"ids":["01EV"]}}`)})
	apiSetup(t, srv.URL)

	if _, err := apiExec(t, "/v2/events", "--body", apiEvent); err != nil {
		t.Fatal(err)
	}
	if req := rec.last(t); req.Method != http.MethodPost || req.Body != apiEvent {
		t.Errorf("a body with GET must become POST: %s %s", req.Method, req.Body)
	}

	if _, err := apiExec(t, "/v2/events", "-X", "put", "--body", apiEvent); err != nil {
		t.Fatal(err)
	}
	if req := rec.last(t); req.Method != http.MethodPut || req.Body != apiEvent {
		t.Errorf("explicit method: %s %s", req.Method, req.Body)
	}

	file := t.TempDir() + "/body.json"
	writeFile(t, file, apiEvent)
	if _, err := apiExec(t, "/v2/events", "--body-file", file); err != nil {
		t.Fatal(err)
	}
	if req := rec.last(t); req.Method != http.MethodPost || req.Body != apiEvent {
		t.Errorf("--body-file: %s %s", req.Method, req.Body)
	}

	setStdin(t, apiEvent)
	if _, err := apiExec(t, "/v2/events", "-X", "PATCH", "--body-file", "-"); err != nil {
		t.Fatal(err)
	}
	if req := rec.last(t); req.Method != http.MethodPatch || req.Body != apiEvent {
		t.Errorf("--body-file -: %s %s", req.Method, req.Body)
	}
}

func TestAPI_BodyErrors(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	apiSetup(t, srv.URL)
	bad := t.TempDir() + "/bad.json"
	writeFile(t, bad, `{"name":`)

	for _, args := range [][]string{
		{"--body", "not json"},
		{"--body-file", bad},
		{"--body", apiEvent, "--body-file", bad},
	} {
		_, err := apiExec(t, append([]string{"/v2/events"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}

	_, err := apiExec(t, "/v2/events", "--body-file", t.TempDir()+"/missing.json")
	requireErrContains(t, err, "reading")

	setStdinClosed(t)
	_, err = apiExec(t, "/v2/events", "--body-file", "-")
	requireErrContains(t, err, "reading stdin")

	if n := len(rec.all()); n != 0 {
		t.Errorf("bad bodies must not send requests, got %d", n)
	}
}

func TestAPI_ErrorStatuses(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/unauthorized": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
		"POST /v2/forbidden":    jsonStatus(http.StatusForbidden, `{"errors":[{"code":"insufficient_scope","message":"missing scope"}]}`),
		"GET /v2/missing":       jsonStatus(http.StatusNotFound, v2NotFound),
		"POST /v2/conflict":     jsonStatus(http.StatusConflict, `{"errors":[{"code":"run_already_ended","message":"run has already ended"}]}`),
		"POST /v1/oops":         jsonStatus(http.StatusBadRequest, `{"code":"invalid_signal","error":"bad thing","data":{"field":"signal"},"status":400}`),
		"POST /v2/empty":        jsonStatus(http.StatusBadRequest, `{}`),
		"POST /v2/plain": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream down"))
		},
	})
	apiSetup(t, srv.URL)
	state.Config.SigningKey = testSigningKey

	for _, tc := range []struct {
		path, method  string
		status, exit  int
		code, msg     string
		printed, data string
	}{
		{"/v2/unauthorized", "POST", 401, clierr.ExitAuth, "authorization_header_missing", "authorization header missing or invalid", `"authorization_header_missing"`, ""},
		{"/v2/forbidden", "POST", 403, clierr.ExitAuth, "insufficient_scope", "missing scope", `"insufficient_scope"`, ""},
		{"/v2/missing", "GET", 404, clierr.ExitNotFound, "not_found", "not found", `"not_found"`, ""},
		{"/v2/conflict", "POST", 409, clierr.ExitConflict, "run_already_ended", "run has already ended", `"run_already_ended"`, ""},
		{"/v1/oops", "POST", 400, clierr.ExitError, "invalid_signal", "bad thing", `"error": "bad thing"`, `{"field":"signal"}`},
		{"/v2/empty", "POST", 400, clierr.ExitError, "", "Bad Request", "{}", ""},
		{"/v2/plain", "POST", 502, clierr.ExitError, "", "Bad Gateway", "upstream down", ""},
	} {
		got, err := apiExec(t, tc.path, "-X", tc.method)
		requireExit(t, err, tc.exit)
		apiErr, ok := inngest.AsAPIError(err)
		if !ok || apiErr.StatusCode != tc.status || apiErr.Code != tc.code || apiErr.Message != tc.msg || string(apiErr.Data) != tc.data {
			t.Errorf("%s: err = %#v", tc.path, apiErr)
		}
		if !strings.Contains(got, tc.printed) {
			t.Errorf("%s: the error body must still be printed, got %q", tc.path, got)
		}
	}
}

func TestAPI_RejectsInvalidPaths(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	apiSetup(t, srv.URL)

	for path, message := range map[string]string{
		srv.URL + "/v2/runs":                              "relative to the API base URL",
		strings.TrimPrefix(srv.URL, "http:") + "/v2/runs": "relative to the API base URL",
		"/v2/%zz": "invalid path",
	} {
		_, err := apiExec(t, path)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, message)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid paths must not send requests, got %d", n)
	}

	if _, err := apiExec(t); err == nil {
		t.Error("api without a path must fail")
	}
}

func TestAPI_DevModeSendsNoCredential(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /api/v2/apps": jsonOK(`{"data":[]}`)})
	setupDevState(t, srv.URL)
	state.APIBaseURL = "http://127.0.0.1:1"

	if _, err := apiExec(t, "/api/v2/apps"); err != nil {
		t.Fatal(err)
	}
	if req := rec.last(t); req.Auth != "" {
		t.Errorf("dev mode must not send the credential: %+v", req)
	}
}

func TestAPI_ExplicitGetWithBodyAndBothBodies(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"/v2/x": jsonOK(`{}`)})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewAPICmd(), "/v2/x", "-X", "get", "--body", `{"a":1}`)
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "GET request cannot have a body")

	file := t.TempDir() + "/body.json"
	writeFile(t, file, `{}`)
	_, err = runCmd(t, NewAPICmd(), "/v2/x", "--body", `{}`, "--body-file", file)
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--body or --body-file")
	if len(rec.all()) != 0 {
		t.Error("usage errors must not send a request")
	}
}
