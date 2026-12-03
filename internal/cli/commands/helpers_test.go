package commands

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

const (
	helpersEventKey  = "evkey-helpers"
	helpersEventPath = "/e/" + helpersEventKey
	helpersEventResp = `{"ids":["01EVT1"],"status":200}`
)

// helpersEventServer returns a mock Event API that accepts events for helpersEventKey.
func helpersEventServer(t *testing.T) (string, *recorder) {
	t.Helper()
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST " + helpersEventPath: jsonOK(helpersEventResp)})
	return srv.URL, rec
}

// helpersSendEvent sends one event through newCloudClient.
func helpersSendEvent(t *testing.T, ctx context.Context) ([]string, error) {
	t.Helper()
	return newCloudClient().SendEvent(ctx, inngest.EventInput{Name: "test/helpers", Data: map[string]any{"a": 1}})
}

func TestHelpers_NewCloudClientEventHost(t *testing.T) {
	envURL, envRec := helpersEventServer(t)
	cfgURL, cfgRec := helpersEventServer(t)
	apiURL, apiRec := helpersEventServer(t)

	cases := []struct {
		name   string
		env    string
		cfg    string
		target *recorder
	}{
		{"env wins", envURL, cfgURL, envRec},
		{"config next", "", cfgURL, cfgRec},
		{"custom api url", "", "", apiRec},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudState(t, apiURL)
			t.Setenv("INNGEST_EVENT_API_BASE_URL", tc.env)
			state.Config.EventKey = helpersEventKey
			state.Config.EventAPIBaseURL = tc.cfg

			before := map[*recorder]int{envRec: len(envRec.all()), cfgRec: len(cfgRec.all()), apiRec: len(apiRec.all())}
			ids, err := helpersSendEvent(t, context.Background())
			if err != nil || len(ids) != 1 || ids[0] != "01EVT1" {
				t.Fatalf("send: %v %v", ids, err)
			}
			for rec, n := range before {
				grew := len(rec.all()) - n
				if rec == tc.target && grew != 1 {
					t.Errorf("target host got %d requests, want 1", grew)
				}
				if rec != tc.target && grew != 0 {
					t.Errorf("non-target host got %d requests", grew)
				}
			}
			last := tc.target.last(t)
			if last.Path != helpersEventPath || last.Auth != "" || decodeBody(t, last.Body)["name"] != "test/helpers" {
				t.Errorf("event request = %+v", last)
			}
		})
	}
}

func TestHelpers_NewCloudClientDefaultEventHost(t *testing.T) {
	setupCloudState(t, config.DefaultAPIBaseURL)
	state.Config.EventKey = helpersEventKey

	// A cancelled context fails before dialling, and the error names the URL.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := helpersSendEvent(t, ctx)
	requireErrContains(t, err, "https://inn.gs/e/")
}

func TestHelpers_NewCloudClientCredentials(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonOK(`{"data":{"id":"acct"}}`),
	})
	setupCloudState(t, srv.URL)
	state.Config = &config.Config{APIKey: "api-key-helpers"}

	if _, err := newCloudClient().GetAccount(context.Background()); err != nil {
		t.Fatal(err)
	}
	if auth := rec.last(t).Auth; !strings.Contains(auth, "api-key-helpers") {
		t.Errorf("Authorization = %q, want the API key", auth)
	}
}

func TestHelpers_OutFormatAndToPage(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	for _, f := range []string{testOutputJSON, testOutputText, testOutputTable} {
		state.Output = f
		if string(outFormat()) != f {
			t.Errorf("outFormat() = %q, want %q", outFormat(), f)
		}
	}
	p := toPage(inngest.Page{Cursor: "c1", HasMore: true})
	if p.Cursor != "c1" || !p.HasMore {
		t.Errorf("toPage = %+v", p)
	}
	if p := toPage(inngest.Page{}); p.Cursor != "" || p.HasMore {
		t.Errorf("zero toPage = %+v", p)
	}
}

func TestHelpers_PrintList(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type row struct {
		Label string
	}
	items := []item{{"i1", "one"}}

	var err error
	got := captureStdout(t, func() { err = printList(items, inngest.Page{Cursor: "c9", HasMore: true}, []row{{"ROWVAL"}}) })
	if err != nil {
		t.Fatal(err)
	}
	data, page := decodeList(t, got)
	if len(data) != 1 || data[0]["id"] != "i1" || page["cursor"] != "c9" || page["hasMore"] != true {
		t.Errorf("json list = %s", got)
	}

	state.Output = testOutputTable
	stderr := captureStderr(t, func() {
		got = captureStdout(t, func() { err = printList(items, inngest.Page{Cursor: "c9", HasMore: true}, []row{{"ROWVAL"}}) })
	})
	if err != nil || !strings.Contains(got, "LABEL") || !strings.Contains(got, "ROWVAL") || strings.Contains(got, "i1") {
		t.Errorf("table should render rows: %v\n%s", err, got)
	}
	if !strings.Contains(stderr, "--after c9") {
		t.Errorf("stderr = %q", stderr)
	}

	got = captureStdout(t, func() { err = printList(nil, inngest.Page{}, nil) })
	if err != nil || strings.TrimSpace(got) != "" {
		t.Errorf("empty table = %q (%v)", got, err)
	}
}

func TestHelpers_SplitCSV(t *testing.T) {
	for in, want := range map[string][]string{
		"":               nil,
		" , ,":           nil,
		"a":              {"a"},
		" a, b ,,c ,":    {"a", "b", "c"},
		"QUEUED,RUNNING": {"QUEUED", "RUNNING"},
	} {
		if got := splitCSV(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitCSV(%q) = %#v, want %#v", in, got, want)
		}
	}
}

func TestHelpers_ParseSince(t *testing.T) {
	got, err := parseSince("since", "90m")
	if err != nil || time.Since(got) < 89*time.Minute || time.Since(got) > 91*time.Minute {
		t.Errorf("duration: %v %v", got, err)
	}
	got, err = parseSince("since", "2024-03-04T05:06:07+02:00")
	if err != nil || !got.Equal(time.Date(2024, 3, 4, 3, 6, 7, 0, time.UTC)) {
		t.Errorf("timestamp: %v %v", got, err)
	}
	_, err = parseSince("until", "last week")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, `invalid --until "last week"`)
}

func TestHelpers_TimeRange(t *testing.T) {
	from, until, err := timeRange("", "")
	if err != nil || !from.IsZero() || until != nil {
		t.Errorf("empty: %v %v %v", from, until, err)
	}

	from, until, err = timeRange("1h", "")
	if err != nil || from.IsZero() || until != nil {
		t.Errorf("since only: %v %v %v", from, until, err)
	}

	from, until, err = timeRange("", "2024-01-01T00:00:00Z")
	if err != nil || !from.IsZero() || until == nil || !until.Equal(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("until only: %v %v %v", from, until, err)
	}

	from, until, err = timeRange("2h", "1h")
	if err != nil || until == nil || !from.Before(*until) {
		t.Errorf("both: %v %v %v", from, until, err)
	}

	for _, tc := range [][2]string{
		{"1h", "2h"},
		{"2024-01-01T00:00:00Z", "2024-01-01T00:00:00Z"},
		{"bogus", ""},
		{"1h", "bogus"},
		{"bogus", "1h"},
	} {
		from, until, err := timeRange(tc[0], tc[1])
		requireExit(t, err, clierr.ExitUsage)
		if !from.IsZero() || until != nil {
			t.Errorf("%v: values must be zero on error: %v %v", tc, from, until)
		}
	}
	_, _, err = timeRange("1h", "2h")
	requireErrContains(t, err, "--since must be before --until")
}

func TestHelpers_UpperList(t *testing.T) {
	allowed := []string{"ASC", "DESC"}
	got, err := upperList("order", []string{"asc", "Desc"}, allowed)
	if err != nil || !reflect.DeepEqual(got, []string{"ASC", "DESC"}) {
		t.Errorf("upperList = %v %v", got, err)
	}
	got, err = upperList("order", nil, allowed)
	if err != nil || len(got) != 0 {
		t.Errorf("empty = %v %v", got, err)
	}
	got, err = upperList("order", []string{"asc", "sideways"}, allowed)
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, `invalid --order "sideways": use ASC, DESC`)
	if got != nil {
		t.Errorf("values on error = %v", got)
	}
}

func TestHelpers_RequireAppForFunction(t *testing.T) {
	requireExit(t, requireAppForFunction("fn-1", ""), clierr.ExitUsage)
	requireErrContains(t, requireAppForFunction("fn-1", ""), "--function needs --app")
	for _, tc := range [][2]string{{"fn-1", "app-1"}, {"", ""}, {"", "app-1"}} {
		if err := requireAppForFunction(tc[0], tc[1]); err != nil {
			t.Errorf("%v: %v", tc, err)
		}
	}
}

func TestHelpers_ReadInput(t *testing.T) {
	_, err := readInput("{}", "file.json")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "not both")

	if b, err := readInput(`{"a":1}`, ""); err != nil || string(b) != `{"a":1}` {
		t.Errorf("--data = %q %v", b, err)
	}

	file := t.TempDir() + "/in.json"
	writeFile(t, file, `{"file":true}`)
	if b, err := readInput("", file); err != nil || string(b) != `{"file":true}` {
		t.Errorf("--data-file = %q %v", b, err)
	}

	_, err = readInput("", t.TempDir()+"/missing.json")
	requireErrContains(t, err, "reading")
	requireErrContains(t, err, "missing.json")

	if b, err := readInput("", ""); err != nil || b != nil {
		t.Errorf("nothing = %q %v", b, err)
	}

	setStdin(t, `{"stdin":1}`)
	if b, err := readInput("", "-"); err != nil || string(b) != `{"stdin":1}` {
		t.Errorf("stdin = %q %v", b, err)
	}

	setStdinClosed(t)
	_, err = readInput("", "-")
	requireErrContains(t, err, "reading stdin")
}

func TestHelpers_ReadJSONInput(t *testing.T) {
	v, err := readJSONInput(`[1,"two"]`, "")
	if err != nil || !reflect.DeepEqual(v, []any{1.0, "two"}) {
		t.Errorf("array = %#v %v", v, err)
	}
	for _, blank := range []string{"", "  \n\t "} {
		if v, err := readJSONInput(blank, ""); err != nil || v != nil {
			t.Errorf("blank %q = %#v %v", blank, v, err)
		}
	}
	_, err = readJSONInput(`{"a":`, "")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "invalid JSON input")

	_, err = readJSONInput("1", "x.json")
	requireExit(t, err, clierr.ExitUsage)

	setStdin(t, ` "str" `)
	if v, err := readJSONInput("", "-"); err != nil || v != "str" {
		t.Errorf("stdin = %#v %v", v, err)
	}
}

func TestHelpers_ReadObjectInput(t *testing.T) {
	obj, err := readObjectInput(`{"k":"v"}`, "")
	if err != nil || obj["k"] != "v" {
		t.Errorf("object = %v %v", obj, err)
	}
	obj, err = readObjectInput("", "")
	if err != nil || obj == nil || len(obj) != 0 {
		t.Errorf("nothing = %#v %v", obj, err)
	}
	for _, in := range []string{`[1]`, `"s"`, `42`, `true`} {
		obj, err := readObjectInput(in, "")
		requireExit(t, err, clierr.ExitUsage)
		if obj != nil {
			t.Errorf("%s: obj on error = %v", in, obj)
		}
	}
	_, err = readObjectInput(`[1]`, "")
	requireErrContains(t, err, "must be a JSON object")

	_, err = readObjectInput("{", "")
	requireErrContains(t, err, "invalid JSON input")
}

func TestHelpers_AddConfirmFlags(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		yes, dryRun bool
	}{
		{nil, false, false},
		{[]string{"--yes"}, true, false},
		{[]string{"-y"}, true, false},
		{[]string{"--force"}, true, false},
		{[]string{"--dry-run"}, false, true},
		{[]string{"-y", "--dry-run"}, true, true},
	} {
		var yes, dryRun bool
		cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
		addConfirmFlags(cmd, &yes, &dryRun)
		if _, err := runCmd(t, cmd, tc.args...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if yes != tc.yes || dryRun != tc.dryRun {
			t.Errorf("%v: yes=%v dryRun=%v", tc.args, yes, dryRun)
		}
		if f := cmd.Flags().Lookup("force"); f == nil || !f.Hidden {
			t.Error("--force must be a hidden alias")
		}
	}
}

func TestHelpers_Confirm(t *testing.T) {
	setInteractive(t, false)
	if err := confirm(true, "delete everything"); err != nil {
		t.Errorf("--yes: %v", err)
	}
	err := confirm(false, "delete everything")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "refusing to delete everything without confirmation: pass --yes")

	setInteractive(t, true)
	for answer, accept := range map[string]bool{
		"y\n": true, "Y\n": true, " yes \n": true, "YES": true,
		"n\n": false, "\n": false, "nope\n": false, "": false, "ye\n": false,
	} {
		setStdin(t, answer)
		var err error
		stderr := captureStderr(t, func() { err = confirm(false, "delete thing") })
		if accept && err != nil {
			t.Errorf("%q: want accept, got %v", answer, err)
		}
		if !accept && !errors.Is(err, errAborted) {
			t.Errorf("%q: want errAborted, got %v", answer, err)
		}
		if stderr != "Delete thing? [y/N] " {
			t.Errorf("%q: prompt = %q", answer, stderr)
		}
	}
}

func TestHelpers_UpperFirst(t *testing.T) {
	for in, want := range map[string]string{"": "", "a": "A", "cancel run": "Cancel run", "Already": "Already", "1st": "1st"} {
		if got := upperFirst(in); got != want {
			t.Errorf("upperFirst(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHelpers_PrintDryRun(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	var err error
	got := captureStdout(t, func() {
		err = printDryRun("cancel run", map[string]any{"method": "POST", "path": "/v2/runs/r1/cancel"})
	})
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeObject(t, got)
	req, _ := obj["request"].(map[string]any)
	if obj["dryRun"] != true || obj["action"] != "cancel run" || req["method"] != "POST" || req["path"] != "/v2/runs/r1/cancel" || len(obj) != 3 {
		t.Errorf("dry run = %v", obj)
	}

	state.Output = testOutputText
	got = captureStdout(t, func() { err = printDryRun("delete", nil) })
	if err != nil || !strings.Contains(got, "dryRun: true") || !strings.Contains(got, "action: delete") {
		t.Errorf("text dry run = %q (%v)", got, err)
	}
}

func TestHelpers_ReadObjectInputRejectsNull(t *testing.T) {
	for _, data := range []string{"null", " null ", "[1]", `"x"`} {
		_, err := readObjectInput(data, "")
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "JSON object")
	}
}
