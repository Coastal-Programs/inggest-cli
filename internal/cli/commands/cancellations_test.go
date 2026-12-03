package commands

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
)

const cancellationsV1List = `{"data":[
	{"id":"c1","name":"cleanup","app_id":"uuid-app","function_id":"app-1-fn-1","started_after":"2024-01-01T00:00:00Z",
	 "started_before":"2024-01-02T00:00:00Z","if":"event.data.x == 1","kind":"bulk","created_at":"2024-01-03T00:00:00Z"},
	{"id":"c2","name":null,"app_id":"uuid-app","function_id":"app-1-fn-2","if":null,"kind":2}
],"metadata":{}}`

func TestCancellationsCmdHasSubcommands(t *testing.T) {
	cmd := NewCancellationsCmd()
	for _, name := range []string{"list", "delete"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewCancellationsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestCancellationsRequireCloud(t *testing.T) {
	for _, args := range [][]string{{"list"}, {"delete", "c1", "--yes"}} {
		t.Run(args[0], func(t *testing.T) {
			srv, rec := newMockServer(t, nil)
			setupDevState(t, srv.URL)

			_, err := runCmd(t, NewCancellationsCmd(), args...)
			requireExit(t, err, clierr.ExitUsage)
			requireErrContains(t, err, "cancellations "+args[0]+" needs Inngest Cloud; run it without --dev")
			if reqs := rec.all(); len(reqs) != 0 {
				t.Errorf("dev mode must not call the API: %+v", reqs)
			}
		})
	}
}

func TestCancellationsList(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v1/cancellations": jsonOK(cancellationsV1List)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewCancellationsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || page["hasMore"] != false {
		t.Fatalf("items = %v page = %v", items, page)
	}
	want := map[string]any{
		"id": "c1", "name": "cleanup", "appId": "uuid-app", "functionId": "app-1-fn-1", "from": "2024-01-01T00:00:00Z",
		"until": "2024-01-02T00:00:00Z", "if": "event.data.x == 1", "kind": "bulk", "createdAt": "2024-01-03T00:00:00Z",
	}
	for k, v := range want {
		if items[0][k] != v {
			t.Errorf("item[0].%s = %v, want %v", k, items[0][k], v)
		}
	}
	for _, snake := range []string{"app_id", "function_id", "started_after", "created_at"} {
		if _, ok := items[0][snake]; ok {
			t.Errorf("output must use camelCase, found %q", snake)
		}
	}
	if items[1]["kind"] != "2" || items[1]["name"] != nil || items[1]["if"] != nil {
		t.Errorf("item[1] = %v", items[1])
	}
	if last := rec.last(t); last.Path != "/v1/cancellations" || last.Auth == "" {
		t.Errorf("request = %s (auth %q), want a v1 request carrying the signing key", last.Path, last.Auth)
	}
}

func TestCancellationsList_EmptyAndErrors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v1/cancellations": jsonOK(`{"data":[]}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewCancellationsCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := decodeList(t, got); len(items) != 0 {
		t.Errorf("items = %v", items)
	}

	state.Config = &config.Config{APIKey: "x"}
	_, err = runCmd(t, NewCancellationsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing cancellations")
	requireErrContains(t, err, "signing key")
}

func TestCancellationsList_HTTPError(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v1/cancellations": jsonStatus(http.StatusUnauthorized, `{"error":"invalid signing key","status":401}`),
	})
	setupCloudState(t, srv.URL)
	_, err := runCmd(t, NewCancellationsCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "invalid signing key")
}

func TestCancellationsDelete(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"DELETE /v1/cancellations/c1":   jsonOK(`{"data":null}`),
		"DELETE /v1/cancellations/gone": jsonStatus(http.StatusNotFound, `{"error":"cancellation not found","status":404}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewCancellationsCmd(), "delete", "c1", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "c1" || obj["deleted"] != true {
		t.Errorf("result = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodDelete || last.Path != "/v1/cancellations/c1" || last.Auth == "" {
		t.Errorf("request = %s %s (auth %q)", last.Method, last.Path, last.Auth)
	}

	if _, err := runCmd(t, NewCancellationsCmd(), "delete", "c1", "--force"); err != nil {
		t.Errorf("--force alias: %v", err)
	}

	_, err = runCmd(t, NewCancellationsCmd(), "delete", "gone", "-y")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "deleting cancellation")

	state.Config = &config.Config{APIKey: "x"}
	_, err = runCmd(t, NewCancellationsCmd(), "delete", "c1", "--yes")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "signing key")

	_, err = runCmd(t, NewCancellationsCmd(), "delete")
	if err == nil {
		t.Error("delete requires an ID")
	}
}

func TestCancellationsDelete_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"DELETE /v1/cancellations/c1": jsonOK(`{"data":null}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewCancellationsCmd(), "delete", "c1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	if req, _ := obj["request"].(map[string]any); obj["dryRun"] != true || obj["action"] != "delete cancellation" || req["id"] != "c1" {
		t.Errorf("dry run = %v", obj)
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewCancellationsCmd(), "delete", "c1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "delete cancellation c1")

	setInteractive(t, true)
	setStdin(t, "no\n")
	_, stderr, err := runCmdStderr(t, NewCancellationsCmd(), "delete", "c1")
	requireErrContains(t, err, "aborted")
	if !strings.Contains(stderr, "Delete cancellation c1? [y/N]") {
		t.Errorf("prompt = %q", stderr)
	}
	if len(rec.all()) != 0 {
		t.Errorf("dry runs, refusals and declined prompts must not call the API: %+v", rec.all())
	}

	setStdin(t, "y\n")
	if _, _, err := runCmdStderr(t, NewCancellationsCmd(), "delete", "c1"); err != nil || len(rec.all()) != 1 {
		t.Fatalf("confirmed delete: %v", err)
	}
}

func TestSignalsCmdHasSubcommands(t *testing.T) {
	cmd := NewSignalsCmd()
	if sub, _, err := cmd.Find([]string{"send"}); err != nil || sub.Name() != "send" {
		t.Error("expected subcommand send")
	}
	if _, err := runCmd(t, NewSignalsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestSignalsSend(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v1/signals": jsonOK(`{"data":{"run_id":"01RUN9"}}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewSignalsCmd(), "send", "order-123", "--data", `{"approved":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); len(obj) != 2 || obj["signal"] != "order-123" || obj["runId"] != "01RUN9" {
		t.Errorf("result = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPost || last.Path != "/v1/signals" || last.Auth == "" {
		t.Errorf("request = %s %s (auth %q)", last.Method, last.Path, last.Auth)
	}
	body := decodeBody(t, last.Body)
	if data, _ := body["data"].(map[string]any); body["signal"] != "order-123" || data["approved"] != true {
		t.Errorf("body = %s", last.Body)
	}

	// Any JSON value is accepted; nothing sends an empty object.
	if _, err := runCmd(t, NewSignalsCmd(), "send", "s", "-d", `[1,2]`); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":[1,2],"signal":"s"}` {
		t.Errorf("array body = %s", body)
	}
	if _, err := runCmd(t, NewSignalsCmd(), "send", "s"); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{},"signal":"s"}` {
		t.Errorf("empty body = %s", body)
	}

	file := t.TempDir() + "/signal.json"
	writeFile(t, file, `{"from":"file"}`)
	if _, err := runCmd(t, NewSignalsCmd(), "send", "s", "--data-file", file); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":{"from":"file"},"signal":"s"}` {
		t.Errorf("file body = %s", body)
	}

	setStdin(t, `"stdin"`)
	if _, err := runCmd(t, NewSignalsCmd(), "send", "s", "--data-file", "-"); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"data":"stdin","signal":"s"}` {
		t.Errorf("stdin body = %s", body)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewSignalsCmd(), "send", "s")
	if err != nil || !strings.Contains(got, "runId: 01RUN9") || !strings.Contains(got, "signal: s") {
		t.Errorf("text output = %q (%v)", got, err)
	}
}

func TestSignalsSend_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v1/signals": jsonStatus(http.StatusNotFound, `{"error":"No signal found","status":404}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewSignalsCmd(), "send", "nobody-waiting")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "sending signal")
	requireErrContains(t, err, "No signal found")

	n := len(rec.all())
	for _, args := range [][]string{{"--data", `{bad`}, {"--data", "{}", "--data-file", "x"}} {
		_, err := runCmd(t, NewSignalsCmd(), append([]string{"send", "s"}, args...)...)
		requireExit(t, err, clierr.ExitUsage)
	}
	_, err = runCmd(t, NewSignalsCmd(), "send", "s", "--data-file", t.TempDir()+"/missing.json")
	requireErrContains(t, err, "reading")
	if len(rec.all()) != n {
		t.Error("invalid input must not reach the API")
	}

	state.Config = &config.Config{APIKey: "x"}
	_, err = runCmd(t, NewSignalsCmd(), "send", "s")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "signing key")

	_, err = runCmd(t, NewSignalsCmd(), "send")
	if err == nil {
		t.Error("send requires a signal")
	}
}

func TestSignalsSend_DevModeHasNoAuth(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v1/signals": jsonOK(`{"data":{"run_id":"01DEV"}}`)})
	setupDevState(t, srv.URL)
	state.Config = &config.Config{}

	got, err := runCmd(t, NewSignalsCmd(), "send", "s")
	if err != nil {
		t.Fatal(err)
	}
	if decodeObject(t, got)["runId"] != "01DEV" || rec.last(t).Auth != "" {
		t.Errorf("dev signal = %s (auth %q)", got, rec.last(t).Auth)
	}
}
