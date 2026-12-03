package commands

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
)

const (
	// envListBody has a production env with no type (protobuf omits the zero
	// enum), a branch env and an archived test env.
	envListBody = `{"data":[
		{"id":"env-prod","name":"Production","isArchived":false},
		{"id":"env-stg","name":"Staging","type":"BRANCH","isArchived":false},
		{"id":"env-old","name":"Old","type":"TEST","isArchived":true}],"page":{"hasMore":false}}`
	envStagingJSON = `{"id":"env-stg","name":"Staging","type":"BRANCH","isArchived":false}`
)

// envMockServer serves envListBody on GET /v2/envs plus extra handlers.
func envMockServer(t *testing.T, extra map[string]http.HandlerFunc) (string, *recorder) {
	t.Helper()
	handlers := map[string]http.HandlerFunc{"GET /v2/envs": jsonOK(envListBody)}
	maps.Copy(handlers, extra)
	srv, rec := newMockServer(t, handlers)
	return srv.URL, rec
}

// envReadSavedConfig reads the config file a test saved to.
func envReadSavedConfig(t *testing.T) config.Config {
	t.Helper()
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading saved config: %v", err)
	}
	var cfg config.Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("decoding saved config: %v\n%s", err, b)
	}
	return cfg
}

// envMethods returns the methods of the recorded requests, in order.
func envMethods(rec *recorder) []string {
	reqs := rec.all()
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

func TestEnvCmdHasSubcommands(t *testing.T) {
	cmd := NewEnvCmd()
	for _, name := range []string{"list", "use", "get", "create", "archive", "unarchive"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewEnvCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
	archive, _, _ := cmd.Find([]string{"archive"})
	unarchive, _, _ := cmd.Find([]string{"unarchive"})
	if archive.Short != "Archive an environment" || unarchive.Short != "Unarchive an environment" {
		t.Errorf("shorts = %q / %q", archive.Short, unarchive.Short)
	}
	if archive.Flags().Lookup("yes") == nil || archive.Flags().Lookup("dry-run") == nil ||
		unarchive.Flags().Lookup("yes") == nil || unarchive.Flags().Lookup("dry-run") == nil {
		t.Error("archive and unarchive both take --yes/--dry-run")
	}
}

func TestEnvList_JSON(t *testing.T) {
	srvURL, rec := envMockServer(t, nil)
	setupCloudState(t, srvURL)

	got, err := runCmd(t, NewEnvCmd(), "list")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 3 || page["hasMore"] != false {
		t.Fatalf("items = %v page = %v", items, page)
	}
	if items[0]["type"] != "PRODUCTION" || items[1]["type"] != "BRANCH" || items[2]["isArchived"] != true {
		t.Errorf("items = %v", items)
	}
	if q := rec.last(t).Query; len(q["limit"]) != 1 || q["limit"][0] != "100" {
		t.Errorf("query = %v", q)
	}
}

func TestEnvList_TableMarksActive(t *testing.T) {
	srvURL, _ := envMockServer(t, nil)
	setupCloudState(t, srvURL)
	state.Output = testOutputTable

	for _, active := range []string{"staging", "env-stg"} {
		state.Env = active
		got, err := runCmd(t, NewEnvCmd(), "list")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"NAME", "TYPE", "ID", "ARCHIVED", "ACTIVE", "PRODUCTION", "BRANCH", "TEST"} {
			if !strings.Contains(got, want) {
				t.Errorf("table missing %q:\n%s", want, got)
			}
		}
		marked := 0
		for line := range strings.SplitSeq(got, "\n") {
			if strings.Contains(line, "◀") {
				marked++
				if !strings.Contains(line, "Staging") {
					t.Errorf("state.Env=%s marked the wrong row: %q", active, line)
				}
			}
		}
		if marked != 1 {
			t.Errorf("state.Env=%s: %d rows marked active:\n%s", active, marked, got)
		}
	}
}

func TestEnvList_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/envs": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEnvCmd(), "list")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing environments")
}

func TestEnvGet(t *testing.T) {
	srvURL, _ := envMockServer(t, nil)
	setupCloudState(t, srvURL)

	for _, arg := range []string{"env-stg", "staging", "STAGING"} {
		got, err := runCmd(t, NewEnvCmd(), "get", arg)
		if err != nil {
			t.Fatalf("get %s: %v", arg, err)
		}
		if obj := decodeObject(t, got); obj["id"] != "env-stg" || obj["name"] != "Staging" {
			t.Errorf("get %s = %v", arg, obj)
		}
	}

	got, err := runCmd(t, NewEnvCmd(), "get", "production")
	if err != nil || decodeObject(t, got)["type"] != "PRODUCTION" {
		t.Errorf("a missing type must decode as PRODUCTION: %v %s", err, got)
	}

	_, err = runCmd(t, NewEnvCmd(), "get", "nope")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "getting environment")
	requireErrContains(t, err, `"nope" not found`)
}

func TestEnvGet_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/envs": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEnvCmd(), "get", "staging")
	requireExit(t, err, clierr.ExitAuth)
}

func TestEnvCreate(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/envs": jsonOK(`{"data":{"id":"env-new","name":"feature-x","type":"BRANCH"}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewEnvCmd(), "create", "feature-x")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["id"] != "env-new" || obj["type"] != "BRANCH" {
		t.Errorf("env = %v", obj)
	}
	if body := decodeBody(t, rec.last(t).Body); len(body) != 1 || body["name"] != "feature-x" {
		t.Errorf("body = %v", body)
	}

	if _, err := runCmd(t, NewEnvCmd(), "create", "feature-x", "--id", "fx"); err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, rec.last(t).Body); len(body) != 2 || body["name"] != "feature-x" || body["id"] != "fx" {
		t.Errorf("body with --id = %v", body)
	}
}

func TestEnvCreate_Error(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/envs": jsonStatus(http.StatusConflict, `{"errors":[{"code":"already_exists","message":"environment exists"}]}`),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewEnvCmd(), "create", "dup")
	requireExit(t, err, clierr.ExitConflict)
	requireErrContains(t, err, "creating environment")

	_, err = runCmd(t, NewEnvCmd(), "create")
	if err == nil {
		t.Error("create needs a name")
	}
}

func TestEnvArchive(t *testing.T) {
	srvURL, rec := envMockServer(t, map[string]http.HandlerFunc{
		"PATCH /v2/envs/env-stg": jsonOK(`{"data":{"id":"env-stg","name":"Staging","type":"BRANCH","isArchived":true}}`),
	})
	setupCloudState(t, srvURL)

	got, err := runCmd(t, NewEnvCmd(), "archive", "staging", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["isArchived"] != true || obj["id"] != "env-stg" {
		t.Errorf("env = %v", obj)
	}
	last := rec.last(t)
	if last.Method != http.MethodPatch || last.Path != "/v2/envs/env-stg" || last.Body != `{"isArchived":true}` {
		t.Errorf("request = %s %s %s", last.Method, last.Path, last.Body)
	}
}

func TestEnvArchive_ConfirmationAndDryRun(t *testing.T) {
	srvURL, rec := envMockServer(t, map[string]http.HandlerFunc{
		"PATCH /v2/envs/env-stg": jsonOK(`{"data":` + envStagingJSON + `}`),
	})
	setupCloudState(t, srvURL)

	got, err := runCmd(t, NewEnvCmd(), "archive", "Staging", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "archive environment" || req["id"] != "env-stg" || req["name"] != "Staging" {
		t.Errorf("dry run = %v", obj)
	}

	setInteractive(t, false)
	_, err = runCmd(t, NewEnvCmd(), "archive", "staging")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--yes")

	setInteractive(t, true)
	setStdin(t, "n\n")
	_, stderr, err := runCmdStderr(t, NewEnvCmd(), "archive", "staging")
	requireErrContains(t, err, "aborted")
	if !strings.Contains(stderr, "Archive environment Staging? [y/N]") {
		t.Errorf("prompt = %q", stderr)
	}
	for _, m := range envMethods(rec) {
		if !strings.HasPrefix(m, "GET ") {
			t.Fatalf("dry run / refusal / decline must not archive: %v", envMethods(rec))
		}
	}

	setStdin(t, "y\n")
	if _, _, err := runCmdStderr(t, NewEnvCmd(), "archive", "staging"); err != nil {
		t.Fatalf("confirmed archive: %v", err)
	}
	if last := rec.last(t); last.Method != http.MethodPatch || last.Body != `{"isArchived":true}` {
		t.Errorf("request = %s %s", last.Method, last.Body)
	}
}

func TestEnvArchive_Errors(t *testing.T) {
	srvURL, _ := envMockServer(t, map[string]http.HandlerFunc{
		"PATCH /v2/envs/env-stg": jsonStatus(http.StatusBadRequest, `{"errors":[{"code":"invalid_request","message":"cannot archive"}]}`),
	})
	setupCloudState(t, srvURL)

	_, err := runCmd(t, NewEnvCmd(), "archive", "nope", "--yes")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "finding environment")

	_, err = runCmd(t, NewEnvCmd(), "archive", "staging", "--yes")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "archive environment")
	requireErrContains(t, err, "cannot archive")

	_, err = runCmd(t, NewEnvCmd(), "unarchive", "staging")
	requireErrContains(t, err, "unarchive environment")
}

func TestEnvUnarchive(t *testing.T) {
	srvURL, rec := envMockServer(t, map[string]http.HandlerFunc{
		"PATCH /v2/envs/env-old": jsonOK(`{"data":{"id":"env-old","name":"Old","type":"TEST","isArchived":false}}`),
	})
	setupCloudState(t, srvURL)
	setInteractive(t, false) // unarchive never prompts

	got, err := runCmd(t, NewEnvCmd(), "unarchive", "env-old", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["dryRun"] != true || obj["action"] != "unarchive environment" {
		t.Errorf("dry run = %v", obj)
	}
	if last := rec.last(t); last.Method != http.MethodGet {
		t.Errorf("dry run must not patch: %v", envMethods(rec))
	}

	got, err = runCmd(t, NewEnvCmd(), "unarchive", "old")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["isArchived"] != false || obj["id"] != "env-old" {
		t.Errorf("env = %v", obj)
	}
	if last := rec.last(t); last.Method != http.MethodPatch || last.Path != "/v2/envs/env-old" || last.Body != `{"isArchived":false}` {
		t.Errorf("request = %s %s %s", last.Method, last.Path, last.Body)
	}

	_, err = runCmd(t, NewEnvCmd(), "unarchive", "old", "--yes")
	if err != nil {
		t.Fatalf("unarchive with --yes: %v", err)
	}
}

func TestEnvUse_ChecksAndSaves(t *testing.T) {
	srvURL, rec := envMockServer(t, nil)
	setupCloudState(t, srvURL)

	got, err := runCmd(t, NewEnvCmd(), "use", "staging")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["status"] != "ok" || obj["activeEnv"] != "Staging" || len(obj) != 2 {
		t.Errorf("result = %v", obj)
	}
	if state.Env != "Staging" || state.Config.ActiveEnv != "Staging" {
		t.Errorf("state.Env = %q, cfg.ActiveEnv = %q", state.Env, state.Config.ActiveEnv)
	}
	if saved := envReadSavedConfig(t); saved.ActiveEnv != "Staging" || saved.SigningKey != testSigningKey {
		t.Errorf("saved config = %+v", saved)
	}
	if len(rec.all()) != 1 || rec.last(t).Path != "/v2/envs" {
		t.Errorf("requests = %v", envMethods(rec))
	}

	// Lookup by ID also stores the canonical name.
	if _, err := runCmd(t, NewEnvCmd(), "use", "env-prod"); err != nil {
		t.Fatal(err)
	}
	if saved := envReadSavedConfig(t); saved.ActiveEnv != "Production" {
		t.Errorf("saved active env = %q", saved.ActiveEnv)
	}
}

func TestEnvUse_UnknownEnvLeavesConfig(t *testing.T) {
	srvURL, _ := envMockServer(t, nil)
	setupCloudState(t, srvURL)
	state.Env = "Staging"
	state.Config.ActiveEnv = "Staging"
	if err := state.Config.Save(); err != nil {
		t.Fatal(err)
	}

	previous := *state.Config
	_, err := runCmd(t, NewEnvCmd(), "use", "nope")
	requireExit(t, err, clierr.ExitNotFound)
	requireErrContains(t, err, "checking environment")
	if saved := envReadSavedConfig(t); saved != previous || *state.Config != previous || state.Env != previous.ActiveEnv {
		t.Error("a successful list with no match must leave config and state unchanged")
	}
}

func TestEnvUse_NoCheckWithoutCredentialOrInDevMode(t *testing.T) {
	srv, rec := newMockServer(t, nil)

	setupCloudState(t, srv.URL)
	state.Config = &config.Config{}
	got, err := runCmd(t, NewEnvCmd(), "use", "anything")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["activeEnv"] != "anything" {
		t.Errorf("result = %v", obj)
	}
	if saved := envReadSavedConfig(t); saved.ActiveEnv != "anything" || state.Env != "anything" {
		t.Errorf("saved = %q, state.Env = %q", saved.ActiveEnv, state.Env)
	}

	setupDevState(t, srv.URL)
	if _, err := runCmd(t, NewEnvCmd(), "use", "dev-env"); err != nil {
		t.Fatal(err)
	}
	if saved := envReadSavedConfig(t); saved.ActiveEnv != "dev-env" {
		t.Errorf("saved = %q", saved.ActiveEnv)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("no environment lookup expected, got %d requests", n)
	}
}

func TestEnvUse_WarnsAndSavesWhenListFails(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    string
		timeout time.Duration
	}{
		{"unauthorized", jsonStatus(http.StatusUnauthorized, v2Unauthorized), "API error 401", 0},
		{"forbidden", jsonStatus(http.StatusForbidden, `{"errors":[{"code":"insufficient_scope","message":"missing scope environments:read:list"}]}`), "missing scope environments:read:list", 0},
		{"list endpoint returned 404", jsonStatus(http.StatusNotFound, `{"errors":[{"code":"env_not_found","message":"not found"}]}`), "API error 404", 0},
		{"network error", nil, "request failed", 0},
		{"timeout", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, "context deadline exceeded", 25 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/envs": tc.handler})
			if tc.handler == nil {
				srv.Close()
			}
			setupCloudState(t, srv.URL)
			state.Config.APIKey = "test-scoped-api-key"
			if tc.timeout > 0 {
				state.Timeout = tc.timeout
			}

			var stderr bytes.Buffer
			cmd := NewEnvCmd()
			cmd.SetArgs([]string{"use", "staging"})
			cmd.SetErr(&stderr)
			stdout := captureStdout(t, func() {
				if err := cmd.Execute(); err != nil {
					t.Error(err)
				}
			})
			if got := stderr.String(); !strings.HasPrefix(got, "Warning: could not verify environment staging: ") || !strings.Contains(got, tc.want) {
				t.Errorf("stderr = %q, want verification warning containing %q", got, tc.want)
			}
			if obj := decodeObject(t, stdout); obj["status"] != "ok" || obj["activeEnv"] != "staging" {
				t.Errorf("result = %v", obj)
			}
			if saved := envReadSavedConfig(t); saved.ActiveEnv != "staging" || saved.APIKey != state.Config.APIKey || state.Env != "staging" {
				t.Errorf("environment not saved: saved %q, state %q; API key preserved: %t", saved.ActiveEnv, state.Env, saved.APIKey == state.Config.APIKey)
			}
		})
	}
}

func TestEnvUse_Errors(t *testing.T) {
	setupCloudState(t, "")

	// A config path whose parent is a regular file cannot be written.
	blocker := t.TempDir() + "/not-a-dir"
	writeFile(t, blocker, "x")
	t.Setenv("INNGEST_CLI_CONFIG", blocker+"/cli.json")
	config.ResetForTest()
	state.Config = &config.Config{ActiveEnv: "production"}
	_, err := runCmd(t, NewEnvCmd(), "use", "staging")
	requireErrContains(t, err, "saving config")
	if state.Env == "staging" || state.Config.ActiveEnv != "production" {
		t.Errorf("a failed save must change nothing: env=%q config=%q", state.Env, state.Config.ActiveEnv)
	}

	_, err = runCmd(t, NewEnvCmd(), "use")
	if err == nil {
		t.Error("use needs a name")
	}
}
