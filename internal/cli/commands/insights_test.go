package commands

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

const (
	insightsTablesJSON = `{"data":[
		{"name":"events","description":"Events received","columns":[{"name":"id","type":"String"},{"name":"name","description":"Event name","type":"String"}]},
		{"name":"runs","columns":[{"name":"id","type":"String"}]}]}`
	insightsQueryJSON = `{"data":{
		"columns":[{"name":"name","type":"String"},{"name":"count","type":"UInt64"}],
		"rows":[{"values":["user.signup",3]},{"values":[null,{"x":1},"extra"]}],
		"diagnostics":[{"severity":"WARNING","code":"W1","message":"slow query","position":{"start":0,"end":6,"context":"SELECT"}},
			{"severity":"INFO","message":"fyi"}],
		"info":{"primaryTable":"events","tables":["events"],"limited":true}}}`
	insightsPlainJSON = `{"data":{"columns":[{"name":"n"}],"rows":[{"values":[1]}],"info":{"limited":false}}}`
	insightsSQL       = "SELECT name, count() FROM events GROUP BY name"
)

func TestInsightsCmdHasSubcommands(t *testing.T) {
	cmd := NewInsightsCmd()
	for _, name := range []string{"tables", "query", "ask"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewInsightsCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestInsightsTables_JSON(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/insights/tables": jsonOK(insightsTablesJSON)})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewInsightsCmd(), "tables")
	if err != nil {
		t.Fatal(err)
	}
	items, page := decodeList(t, got)
	if len(items) != 2 || items[0]["name"] != "events" || items[0]["description"] != "Events received" {
		t.Fatalf("items = %v", items)
	}
	cols, _ := items[0]["columns"].([]any)
	if len(cols) != 2 {
		t.Fatalf("columns = %v", items[0]["columns"])
	}
	if col, _ := cols[1].(map[string]any); col["name"] != "name" || col["description"] != "Event name" || col["type"] != "String" {
		t.Errorf("column = %v", cols[1])
	}
	if page["hasMore"] != false || page["cursor"] != nil {
		t.Errorf("page = %v", page)
	}
	if r := rec.last(t); r.Method != http.MethodGet || r.Path != "/v2/insights/tables" || r.Auth == "" {
		t.Errorf("request = %+v", r)
	}
}

func TestInsightsTables_Table(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/insights/tables": jsonOK(insightsTablesJSON)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, err := runCmd(t, NewInsightsCmd(), "tables")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("table lines = %q", lines)
	}
	if f := strings.Fields(lines[0]); strings.Join(f, " ") != "NAME COLUMNS DESCRIPTION" {
		t.Errorf("header = %q", lines[0])
	}
	if f := strings.Fields(lines[1]); strings.Join(f, " ") != "events 2 Events received" {
		t.Errorf("row 1 = %q", lines[1])
	}
	if f := strings.Fields(lines[2]); strings.Join(f, " ") != "runs 1" {
		t.Errorf("row 2 = %q", lines[2])
	}

	// --fields bypasses the friendly table rows and projects the raw items.
	output.SetFields([]string{"name"})
	got, err = runCmd(t, NewInsightsCmd(), "tables")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "COLUMNS") || !strings.Contains(got, "NAME") || !strings.Contains(got, "runs") {
		t.Errorf("--fields table = %q", got)
	}
}

func TestInsightsTables_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"/v2/insights/tables": jsonStatus(http.StatusUnauthorized, v2Unauthorized)})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewInsightsCmd(), "tables")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "listing insights tables")

	if _, err := runCmd(t, NewInsightsCmd(), "tables", "extra"); err == nil {
		t.Error("tables takes no arguments")
	}
}

func TestInsightsQuery_JSON(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/insights/query": jsonOK(insightsQueryJSON)})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewInsightsCmd(), "query", insightsSQL)
	if err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, rec.last(t).Body); len(body) != 1 || body["query"] != insightsSQL {
		t.Errorf("body = %v", body)
	}
	if r := rec.last(t); r.Method != http.MethodPost || r.Path != "/v2/insights/query" {
		t.Errorf("request = %s %s", r.Method, r.Path)
	}

	obj := decodeObject(t, got)
	cols, _ := obj["columns"].([]any)
	rows, _ := obj["rows"].([]any)
	diags, _ := obj["diagnostics"].([]any)
	info, _ := obj["info"].(map[string]any)
	if len(cols) != 2 || len(rows) != 2 || len(diags) != 2 || info["limited"] != true || info["primaryTable"] != "events" {
		t.Fatalf("result = %v", obj)
	}
	values, _ := rows[1].(map[string]any)["values"].([]any)
	if len(values) != 3 || values[0] != nil || values[2] != "extra" {
		t.Errorf("row values = %v", values)
	}
	if pos, _ := diags[0].(map[string]any)["position"].(map[string]any); pos["context"] != "SELECT" {
		t.Errorf("diagnostic position = %v", diags[0])
	}

	want := "warning: slow query\ninfo: fyi\nNote: the result was capped at the row limit; add LIMIT or narrow the query.\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestInsightsQuery_Text(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/insights/query": jsonOK(insightsQueryJSON)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputText

	got, _, err := runCmdStderr(t, NewInsightsCmd(), "query", insightsSQL)
	if err != nil {
		t.Fatal(err)
	}
	want := "name: user.signup\ncount: 3\n\nname: \ncount: {\"x\":1}\ncolumn3: extra\n"
	if got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

func TestInsightsQuery_Table(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/insights/query": jsonOK(insightsQueryJSON)})
	setupCloudState(t, srv.URL)
	state.Output = testOutputTable

	got, _, err := runCmdStderr(t, NewInsightsCmd(), "query", insightsSQL)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("table lines = %q", lines)
	}
	if f := strings.Fields(lines[0]); strings.Join(f, " ") != "name count column3" {
		t.Errorf("header = %q", lines[0])
	}
	if f := strings.Fields(lines[1]); strings.Join(f, " ") != "user.signup 3" {
		t.Errorf("row 1 = %q", lines[1])
	}
	if f := strings.Fields(lines[2]); strings.Join(f, " ") != `{"x":1} extra` {
		t.Errorf("row 2 = %q", lines[2])
	}
}

func TestInsightsQuery_NoRowsAndNoNotes(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/insights/query": jsonOK(`{"data":{"columns":[{"name":"a"}]}}`),
	})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewInsightsCmd(), "query", "SELECT a FROM runs WHERE false")
	if err != nil {
		t.Fatal(err)
	}
	if rows, ok := decodeObject(t, got)["rows"].([]any); !ok || len(rows) != 0 {
		t.Errorf("rows must be an empty array: %s", got)
	}
	if stderr != "" {
		t.Errorf("no diagnostics or limit means no stderr, got %q", stderr)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewInsightsCmd(), "query", "SELECT a FROM runs WHERE false")
	if err != nil || got != "" {
		t.Errorf("text with no rows = %q (%v)", got, err)
	}
}

func TestInsightsQuery_FatalDiagnostics(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/insights/query": jsonOK(`{"data":{"columns":[],"rows":[],"diagnostics":[
			{"severity":"ERROR","message":"syntax error"},{"severity":"WARNING","message":"ignored"},
			{"severity":"error","message":"unknown table"}]}}`),
	})
	setupCloudState(t, srv.URL)

	got, stderr, err := runCmdStderr(t, NewInsightsCmd(), "query", "SELEC")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "query failed: syntax error; unknown table")
	if got != "" || stderr != "" {
		t.Errorf("a failed query must print nothing: stdout=%q stderr=%q", got, stderr)
	}
}

func TestInsightsQuery_File(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/insights/query": jsonOK(insightsPlainJSON)})
	setupCloudState(t, srv.URL)

	file := t.TempDir() + "/q.sql"
	writeFile(t, file, "SELECT 1\n")
	if _, err := runCmd(t, NewInsightsCmd(), "query", "--file", file); err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, rec.last(t).Body); body["query"] != "SELECT 1\n" {
		t.Errorf("file body = %v", body)
	}

	setStdin(t, "SELECT 2")
	if _, err := runCmd(t, NewInsightsCmd(), "query", "--file", "-"); err != nil {
		t.Fatal(err)
	}
	if body := decodeBody(t, rec.last(t).Body); body["query"] != "SELECT 2" {
		t.Errorf("stdin body = %v", body)
	}
}

func TestInsightsQuery_Validation(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"POST /v2/insights/query": jsonOK(insightsPlainJSON)})
	setupCloudState(t, srv.URL)

	file := t.TempDir() + "/q.sql"
	writeFile(t, file, "SELECT 1")
	empty := t.TempDir() + "/empty.sql"
	writeFile(t, empty, " \n\t")

	cases := map[string][]string{
		"argument and --file": {"query", "SELECT 1", "--file", file},
		"nothing":             {"query"},
		"empty file":          {"query", "--file", empty},
	}
	for name, args := range cases {
		_, err := runCmd(t, NewInsightsCmd(), args...)
		requireExit(t, err, clierr.ExitUsage)
		if name == "empty file" {
			requireErrContains(t, err, "empty")
		}
	}

	_, err := runCmd(t, NewInsightsCmd(), "query", "--file", t.TempDir()+"/missing.sql")
	requireErrContains(t, err, "reading")

	setStdinClosed(t)
	_, err = runCmd(t, NewInsightsCmd(), "query", "--file", "-")
	requireErrContains(t, err, "reading stdin")

	if _, err := runCmd(t, NewInsightsCmd(), "query", "SELECT 1", "SELECT 2"); err == nil {
		t.Error("query takes at most one argument")
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid input must not reach the API, got %d requests", n)
	}
}

func TestInsightsQuery_APIErrors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/insights/query": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "secret") {
				jsonStatus(http.StatusForbidden, v2Unauthorized)(w, r)
				return
			}
			jsonStatus(http.StatusInternalServerError, v2ServerError)(w, r)
		},
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewInsightsCmd(), "query", "SELECT secret")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "running query")

	_, err = runCmd(t, NewInsightsCmd(), "query", "SELECT 1")
	requireExit(t, err, clierr.ExitError)
	requireErrContains(t, err, "something went wrong")
}

func TestInsightsAsk(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/insights/query/prompt": jsonOK(`{"data":{"sql":"SELECT count() FROM runs","summary":"Counts runs"}}`),
	})
	setupCloudState(t, srv.URL)

	got, err := runCmd(t, NewInsightsCmd(), "ask", "how many runs?")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["sql"] != "SELECT count() FROM runs" || obj["summary"] != "Counts runs" || len(obj) != 2 {
		t.Errorf("result = %v", obj)
	}
	r := rec.last(t)
	if r.Method != http.MethodPost || r.Path != "/v2/insights/query/prompt" {
		t.Errorf("request = %s %s", r.Method, r.Path)
	}
	if body := decodeBody(t, r.Body); len(body) != 1 || body["prompt"] != "how many runs?" {
		t.Errorf("body = %v", body)
	}

	state.Output = testOutputText
	got, err = runCmd(t, NewInsightsCmd(), "ask", "how many runs?")
	if err != nil || got != "sql: SELECT count() FROM runs\nsummary: Counts runs\n" {
		t.Errorf("text = %q (%v)", got, err)
	}
}

func TestInsightsAsk_Errors(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"POST /v2/insights/query/prompt": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewInsightsCmd(), "ask", "anything")
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "generating query")

	if _, err := runCmd(t, NewInsightsCmd(), "ask"); err == nil {
		t.Error("ask needs a prompt")
	}
	if _, err := runCmd(t, NewInsightsCmd(), "ask", "a", "b"); err == nil {
		t.Error("ask takes exactly one prompt")
	}
}

func TestInsightsHelpers(t *testing.T) {
	headers := []string{"a", "b"}
	if columnName(headers, 1) != "b" || columnName(headers, 2) != "column3" || columnName(nil, 0) != "column1" {
		t.Error("columnName")
	}
	for raw, want := range map[string]string{
		`"text"`: "text", `null`: "", `42`: "42", `true`: "true", `[1,"a"]`: `[1,"a"]`, `{"k":"v"}`: `{"k":"v"}`,
	} {
		if got := insightsCell([]byte(raw)); got != want {
			t.Errorf("insightsCell(%s) = %q, want %q", raw, got, want)
		}
	}
}
