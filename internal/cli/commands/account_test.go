package commands

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
)

const (
	accountJSON      = `{"id":"acct-1","email":"ops@example.com","name":"Acme","createdAt":"2024-01-01T00:00:00Z"}`
	accountUsageJSON = `{"executions":"123","executionsLimit":"1000","periodStart":"2024-01-01T00:00:00Z",
		"executionCap":{"limit":"5000","enforced":true},"seats":{"used":2,"limit":"10"},"limits":{"concurrentSteps":"25"}}`

	keysEventSecret   = "evtkey-0123456789abcdef"
	keysSigningSecret = "signkey-prod-fedcba9876543210"
	keysEventBody     = `{"data":[{"id":"ek-1","name":"Default","environment":"production","key":"` + keysEventSecret + `"}],"page":{"hasMore":false}}`
	keysSigningBody   = `{"data":[{"id":"sk-1","environment":"production","key":"` + keysSigningSecret + `"},{"id":"sk-2","key":"short"}],"page":{"hasMore":false}}`

	webhooksHookJSON = `{"id":"wh-1","name":"Stripe","url":"https://inn.gs/e/abc","transform":"function transform(evt) { return evt; }"}`
)

func TestAccountCmdHasSubcommands(t *testing.T) {
	cmd := NewAccountCmd()
	for _, name := range []string{"get", "usage"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewAccountCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestAccountGet(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account": jsonOK(`{"data":` + accountJSON + `}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAccountCmd(), "get")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "acct-1" || obj["email"] != "ops@example.com" || obj["name"] != "Acme" {
		t.Errorf("account = %v", obj)
	}
	if rec.last(t).Auth == "" {
		t.Error("request must carry a credential")
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewAccountCmd(), "get")
	if err != nil || !strings.Contains(got, "id: acct-1") || !strings.Contains(got, "name: Acme") {
		t.Errorf("text output: %v\n%s", err, got)
	}
}

func TestAccountGet_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/account": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewAccountCmd(), "get")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "getting account")

	_, err = runCmd(t, NewAccountCmd(), "get", "extra")
	if err == nil {
		t.Error("get takes no arguments")
	}
}

func TestAccountUsage(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account/usage": jsonOK(`{"data":` + accountUsageJSON + `}`)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewAccountCmd(), "usage")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"executions": 123`) {
		t.Errorf("string int64 must print as a number:\n%s", got)
	}
	obj := decodeObject(t, got)
	capObj, _ := obj["executionCap"].(map[string]any)
	seats, _ := obj["seats"].(map[string]any)
	limits, _ := obj["limits"].(map[string]any)
	if obj["executions"] != float64(123) || obj["executionsLimit"] != float64(1000) || obj["periodStart"] == nil {
		t.Errorf("usage = %v", obj)
	}
	if capObj["limit"] != float64(5000) || capObj["enforced"] != true || seats["used"] != float64(2) || seats["limit"] != float64(10) {
		t.Errorf("cap = %v seats = %v", capObj, seats)
	}
	if limits["concurrentSteps"] != float64(25) || limits["workers"] != nil || obj["periodEnd"] != nil {
		t.Errorf("optional fields: limits = %v periodEnd = %v", limits, obj["periodEnd"])
	}
	if rec.last(t).Path != "/v2/account/usage" {
		t.Errorf("path = %s", rec.last(t).Path)
	}
}

func TestAccountUsage_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/account/usage": jsonStatus(http.StatusNotFound, v2NotFound),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewAccountCmd(), "usage")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting usage")
}

func TestKeysCmdHasSubcommands(t *testing.T) {
	if sub, _, err := NewKeysCmd().Find([]string{"list"}); err != nil || sub.Name() != "list" {
		t.Error("expected subcommand list")
	}
	if _, err := runCmd(t, NewKeysCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestKeysList_BothTypesMasked(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/keys/events":  jsonOK(keysEventBody),
		"GET /v2/keys/signing": jsonOK(keysSigningBody),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewKeysCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 3 || page["hasMore"] != false {
		t.Fatalf("items = %v page = %v", items, page)
	}
	wantType := []string{"event", "signing", "signing"}
	wantKey := []string{config.Redact(keysEventSecret), config.Redact(keysSigningSecret), "****"}
	for i, item := range items {
		if item["type"] != wantType[i] || item["key"] != wantKey[i] {
			t.Errorf("item %d = %v, want type %s key %s", i, item, wantType[i], wantKey[i])
		}
	}
	if strings.Contains(got, keysEventSecret) || strings.Contains(got, keysSigningSecret) {
		t.Errorf("secrets leaked:\n%s", got)
	}
	reqs := rec.all()
	if len(reqs) != 2 || reqs[0].Path != "/v2/keys/events" || reqs[1].Path != "/v2/keys/signing" {
		t.Errorf("requests = %v", reqs)
	}
}

func TestKeysList_TypeAndReveal(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/keys/events":  jsonOK(keysEventBody),
		"GET /v2/keys/signing": jsonOK(keysSigningBody),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewKeysCmd(), "list", "--type", "event", "--reveal")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	if len(items) != 1 || items[0]["type"] != "event" || items[0]["key"] != keysEventSecret {
		t.Errorf("items = %v", items)
	}
	if len(rec.all()) != 1 || rec.last(t).Path != "/v2/keys/events" {
		t.Errorf("only event keys should be fetched: %v", rec.all())
	}

	state.Output = testOutputTable
	got, err = runCmd(t, NewKeysCmd(), "list", "--type", "signing")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TYPE", "KEY", "sk-1", "sk-2", config.Redact(keysSigningSecret)} {
		if !strings.Contains(got, want) {
			t.Errorf("table missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, keysSigningSecret) || strings.Contains(got, "ek-1") {
		t.Errorf("unexpected content:\n%s", got)
	}
	if rec.last(t).Path != "/v2/keys/signing" {
		t.Errorf("path = %s", rec.last(t).Path)
	}
}

func TestKeysList_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"/v2/keys/events":  jsonOK(keysEventBody),
		"/v2/keys/signing": jsonStatus(http.StatusForbidden, `{"errors":[{"code":"insufficient_scope","message":"forbidden"}]}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewKeysCmd(), "list", "--type", "webhook")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, `invalid --type "webhook"`)
	if len(rec.all()) != 0 {
		t.Error("an invalid --type must not call the API")
	}

	_, err = runCmd(t, NewKeysCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing keys")
}

func TestWebhooksCmdHasSubcommands(t *testing.T) {
	cmd := NewWebhooksCmd()
	for _, name := range []string{"list", "create", "update"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewWebhooksCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestWebhooksRequireCloud(t *testing.T) {
	transform := t.TempDir() + "/transform.js"
	writeFile(t, transform, "function transform(evt) { return evt; }")

	for _, args := range [][]string{
		{"list"},
		{"create", "--name", "Hook", "--transform-file", transform},
		{"update", "wh-1", "--name", "Renamed"},
	} {
		t.Run(args[0], func(t *testing.T) {
			srv, rec := newMockServer(t, nil)
			setupDevState(t, srv.URL)
			state.Env = "staging"

			_, err := runCmd(t, NewWebhooksCmd(), args...)
			requireExit(t, err, clierr.ExitUsage)
			requireErrContains(t, err, "webhooks "+args[0]+" needs Inngest Cloud; run it without --dev")
			if reqs := rec.all(); len(reqs) != 0 {
				t.Errorf("dev mode must not call the API: %+v", reqs)
			}
		})
	}
}

func TestWebhooksList(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/webhooks": jsonOK(`{"data":[` + webhooksHookJSON + `],"page":{"cursor":"w2","hasMore":true}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewWebhooksCmd(), "list", "--limit", "10", "--after", "w1")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 1 || items[0]["id"] != "wh-1" || items[0]["url"] != "https://inn.gs/e/abc" {
		t.Errorf("items = %v", items)
	}
	if page["cursor"] != "w2" || page["hasMore"] != true {
		t.Errorf("page = %v", page)
	}
	q := rec.last(t).Query
	if len(q["limit"]) != 1 || q["limit"][0] != "10" || len(q["cursor"]) != 1 || q["cursor"][0] != "w1" {
		t.Errorf("query = %v", q)
	}

	if _, err := runCmd(t, NewWebhooksCmd(), "list"); err != nil {
		t.Fatal(err)
	}
	if q := rec.last(t).Query; q["limit"][0] != "20" || q["cursor"] != nil {
		t.Errorf("default query = %v", q)
	}
}

func TestWebhooksList_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/webhooks": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewWebhooksCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing webhooks")
}

func TestWebhooksCreate_FullBody(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/webhooks": jsonOK(`{"data":` + webhooksHookJSON + `}`),
	})
	setupCloudState(t, srv.URL)
	dir := t.TempDir()
	writeFile(t, dir+"/transform.js", "function transform(evt) { return evt; }")
	writeFile(t, dir+"/response.js", "function response() { return {}; }")

	got, err := runCmd(t, NewWebhooksCmd(), "create", "--name", "Stripe", "--transform-file", dir+"/transform.js",
		"--response-file", dir+"/response.js", "--events", "stripe/a, ,stripe/b", "--filter", "Deny")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "wh-1" || obj["name"] != "Stripe" {
		t.Errorf("hook = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPost || last.Path != "/v2/webhooks" {
		t.Errorf("request = %s %s", last.Method, last.Path)
	}
	want := `{"name":"Stripe","transform":"function transform(evt) { return evt; }","response":"function response() { return {}; }",` +
		`"eventFilter":{"events":["stripe/a","stripe/b"],"filter":"DENY"}}`
	if last.Body != want {
		t.Errorf("body = %s\nwant   %s", last.Body, want)
	}
}

func TestWebhooksCreate_MinimalFromStdin(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/webhooks": jsonOK(`{"data":` + webhooksHookJSON + `}`),
	})
	setupCloudState(t, srv.URL)
	setStdin(t, "return evt;")

	if _, err := runCmd(t, NewWebhooksCmd(), "create", "--name", "Hook", "--transform-file", "-"); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, rec.last(t).Body)
	if len(body) != 2 || body["name"] != "Hook" || body["transform"] != "return evt;" {
		t.Errorf("body = %v", body)
	}

	// --filter alone (no --events) sends no filter.
	setStdin(t, "x")
	if _, err := runCmd(t, NewWebhooksCmd(), "create", "--name", "Hook", "--transform-file", "-", "--filter", "allow"); err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, rec.last(t).Body); body["eventFilter"] != nil {
		t.Errorf("body = %v", body)
	}

	setStdin(t, "x")
	if _, err := runCmd(t, NewWebhooksCmd(), "create", "--name", "Hook", "--transform-file", "-", "--events", "a"); err != nil {
		t.Fatal(err)
	}
	filter, _ := decodeBody(t, rec.last(t).Body)["eventFilter"].(map[string]any)
	if filter["filter"] != "ALLOW" {
		t.Errorf("default filter = %v", filter)
	}
}

func TestWebhooksCreate_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/webhooks": jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"transform does not compile"}]}`),
	})
	setupCloudState(t, srv.URL)
	dir := t.TempDir()
	transform := dir + "/transform.js"
	writeFile(t, transform, "bad(")

	_, err := runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", dir+"/missing.js")
	requireErrContains(t, err, "reading "+dir+"/missing.js")

	_, err = runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", transform, "--response-file", dir+"/nope.js")
	requireErrContains(t, err, "reading "+dir+"/nope.js")

	setStdinClosed(t)
	_, err = runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", "-")
	requireErrContains(t, err, "reading stdin")

	_, err = runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", transform, "--events", "a", "--filter", "block")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, `invalid --filter "block"`)

	if len(rec.all()) != 0 {
		t.Fatalf("invalid input must not call the API: %v", rec.all())
	}

	_, err = runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", transform)
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "creating webhook")
	requireErrContains(t, err, "transform does not compile")

	for _, args := range [][]string{{"--name", "n"}, {"--transform-file", transform}} {
		_, err = runCmd(t, NewWebhooksCmd(), append([]string{"create"}, args...)...)
		requireErrContains(t, err, "required flag")
	}
}

func TestWebhooksUpdate(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/webhooks/wh-1": jsonOK(`{"data":` + webhooksHookJSON + `}`),
	})
	setupCloudState(t, srv.URL)
	transform := t.TempDir() + "/t.js"
	writeFile(t, transform, "return evt;")

	got, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--yes", "--name", "Renamed")
	if err != nil {
		t.Fatal(err)
	}
	if decodeObject(t, got)["id"] != "wh-1" {
		t.Errorf("hook = %s", got)
	}
	if last := rec.last(t); last.Method != http.MethodPost || last.Path != "/v2/webhooks/wh-1" || last.Body != `{"name":"Renamed"}` {
		t.Errorf("request = %s %s %s", last.Method, last.Path, last.Body)
	}

	if _, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--yes", "--transform-file", transform); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"transform":"return evt;"}` {
		t.Errorf("transform-only body = %s", body)
	}

	if _, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--yes", "--name", "Both", "--transform-file", transform); err != nil {
		t.Fatal(err)
	}
	if body := rec.last(t).Body; body != `{"name":"Both","transform":"return evt;"}` {
		t.Errorf("both body = %s", body)
	}
}

func TestWebhooksUpdate_ConfirmationAndDryRun(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)
	setInteractive(t, false)

	_, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--name", "Renamed")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "refusing to update webhook wh-1 without confirmation: pass --yes")

	transform := t.TempDir() + "/t.js"
	writeFile(t, transform, "return evt;")
	got, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--name", "Renamed", "--transform-file", transform, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "update webhook" || len(req) != 2 || req["name"] != "Renamed" || req["transform"] != "return evt;" {
		t.Errorf("dry run = %v", obj)
	}
	if reqs := rec.all(); len(reqs) != 0 {
		t.Errorf("refusals and dry runs must not call the API: %+v", reqs)
	}
}

func TestWebhooksUpdate_Errors(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/webhooks/missing": jsonStatus(http.StatusNotFound, v2NotFound),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewWebhooksCmd(), "update", "wh-1")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--name and/or --transform-file")

	missing := t.TempDir() + "/missing.js"
	_, err = runCmd(t, NewWebhooksCmd(), "update", "wh-1", "--yes", "--transform-file", missing)
	requireErrContains(t, err, "reading "+missing)

	if len(rec.all()) != 0 {
		t.Fatalf("invalid input must not call the API: %v", rec.all())
	}

	_, err = runCmd(t, NewWebhooksCmd(), "update", "missing", "--yes", "--name", "x")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "updating webhook")

	_, err = runCmd(t, NewWebhooksCmd(), "update")
	if err == nil {
		t.Error("update needs a webhook ID")
	}
}

func TestWebhooks_EmptyTransformFile(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{})
	setupCloudState(t, srv.URL)
	empty := t.TempDir() + "/empty.js"
	writeFile(t, empty, "  \n")
	_, err := runCmd(t, NewWebhooksCmd(), "update", "wh1", "--yes", "--transform-file", empty)
	requireExit(t, err, clierr.ExitUsage)
	_, err = runCmd(t, NewWebhooksCmd(), "create", "--name", "n", "--transform-file", empty)
	requireExit(t, err, clierr.ExitUsage)
	if len(rec.all()) != 0 {
		t.Error("an empty transform must not reach the API")
	}
}
