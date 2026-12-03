package output_test

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// captureStdout replaces os.Stdout with a pipe for the duration of fn,
// returning everything written to it.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r)
		done <- buf.String()
	}()

	fnErr := fn()
	w.Close()
	os.Stdout = old
	return <-done, fnErr
}

// captureStderr replaces os.Stderr with a pipe for the duration of fn.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r)
		done <- buf.String()
	}()

	fn()
	w.Close()
	os.Stderr = old
	return <-done
}

// withFields sets the global --fields projection for one test.
func withFields(t *testing.T, f ...string) {
	t.Helper()
	output.SetFields(f)
	t.Cleanup(func() { output.SetFields(nil) })
}

type item struct {
	ID       string            `json:"id"`
	Status   string            `json:"status"`
	Count    int               `json:"count"`
	Nested   map[string]string `json:"nested,omitempty"`
	OK       bool              `json:"ok"`
	Optional *string           `json:"optional"`
}

func mustPrint(t *testing.T, data any, format output.Format) string {
	t.Helper()
	got, err := captureStdout(t, func() error { return output.Print(data, format) })
	if err != nil {
		t.Fatalf("Print: %v", err)
	}
	return got
}

func TestParseFormat(t *testing.T) {
	for _, in := range []string{"json", "TEXT", " table "} {
		if _, err := output.ParseFormat(in); err != nil {
			t.Errorf("ParseFormat(%q) = %v", in, err)
		}
	}
	if _, err := output.ParseFormat("yaml"); err == nil || !strings.Contains(err.Error(), "yaml") {
		t.Errorf("ParseFormat(yaml) error = %v", err)
	}
}

func TestPrint_JSONKeepsFieldOrderAndExactNumbers(t *testing.T) {
	got := mustPrint(t, map[string]any{"b": 1, "a": json.Number("12345678901234567890")}, output.FormatJSON)
	if !strings.Contains(got, "12345678901234567890") {
		t.Errorf("number lost precision: %s", got)
	}
	got = mustPrint(t, item{ID: "r1", Status: "OK"}, output.FormatJSON)
	if strings.Index(got, `"id"`) > strings.Index(got, `"status"`) {
		t.Errorf("struct field order not preserved: %s", got)
	}
}

func TestPrint_DefaultFormatIsJSON(t *testing.T) {
	got := mustPrint(t, map[string]int{"a": 1}, output.Format("other"))
	var m map[string]int
	if err := json.Unmarshal([]byte(got), &m); err != nil || m["a"] != 1 {
		t.Errorf("expected JSON, got %q", got)
	}
}

func TestPrint_UnmarshalableValue(t *testing.T) {
	if _, err := captureStdout(t, func() error { return output.Print(math.Inf(1), output.FormatJSON) }); err == nil {
		t.Error("expected an error for +Inf")
	}
	if _, err := captureStdout(t, func() error { return output.Print(make(chan int), output.FormatJSON) }); err == nil {
		t.Error("expected an error for a channel")
	}
}

func TestPrint_TextObjectUsesJSONKeysAndEncodesNested(t *testing.T) {
	got := mustPrint(t, item{ID: "r1", Status: "OK", Count: 2, Nested: map[string]string{"k": "v"}, OK: true}, output.FormatText)
	for _, want := range []string{"id: r1\n", "status: OK\n", "count: 2\n", `nested: {"k":"v"}`, "ok: true\n", "optional: \n"} {
		if !strings.Contains(got, want) {
			t.Errorf("text output missing %q:\n%s", want, got)
		}
	}
}

func TestPrint_TextArrayOfObjectsAndScalars(t *testing.T) {
	got := mustPrint(t, []item{{ID: "a"}, {ID: "b"}}, output.FormatText)
	if !strings.Contains(got, "id: a\n") || !strings.Contains(got, "\n\nid: b\n") {
		t.Errorf("expected blank-line separated blocks:\n%s", got)
	}
	got = mustPrint(t, []any{"x", 1, nil}, output.FormatText)
	if got != "x\n1\n\n" {
		t.Errorf("scalar lines = %q", got)
	}
	got = mustPrint(t, "plain", output.FormatText)
	if got != "plain\n" {
		t.Errorf("scalar = %q", got)
	}
}

func TestPrint_TableHeadersAndCells(t *testing.T) {
	got := mustPrint(t, []item{{ID: "r1", Status: "OK", Nested: map[string]string{"k": "v"}}, {ID: "r2", Status: "FAILED"}}, output.FormatTable)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected header + 2 rows, got:\n%s", got)
	}
	for _, h := range []string{"ID", "STATUS", "COUNT", "NESTED", "OK", "OPTIONAL"} {
		if !strings.Contains(lines[0], h) {
			t.Errorf("header missing %s: %q", h, lines[0])
		}
	}
	if !strings.Contains(lines[1], `{"k":"v"}`) {
		t.Errorf("nested value not JSON-encoded: %q", lines[1])
	}
}

func TestPrint_TableCamelCaseHeaders(t *testing.T) {
	got := mustPrint(t, []map[string]any{{"functionId": "f", "ID": "x"}}, output.FormatTable)
	if !strings.Contains(got, "FUNCTION_ID") || !strings.Contains(got, "ID") {
		t.Errorf("headers = %q", got)
	}
}

func TestPrint_TableFallsBackToText(t *testing.T) {
	if got := mustPrint(t, []string{"a", "b"}, output.FormatTable); got != "a\nb\n" {
		t.Errorf("scalar slice = %q", got)
	}
	if got := mustPrint(t, []any{map[string]int{"a": 1}, "x"}, output.FormatTable); !strings.Contains(got, "a: 1") {
		t.Errorf("mixed slice = %q", got)
	}
	if got := mustPrint(t, []item{}, output.FormatTable); got != "" {
		t.Errorf("empty slice = %q", got)
	}
	if got := mustPrint(t, item{ID: "x"}, output.FormatTable); !strings.Contains(got, "id: x") {
		t.Errorf("object = %q", got)
	}
}

func TestNewList_NilBecomesEmpty(t *testing.T) {
	var nilSlice []item
	got := mustPrint(t, output.NewList(nilSlice, output.Page{}), output.FormatJSON)
	if !strings.Contains(got, `"data": []`) || !strings.Contains(got, `"hasMore": false`) {
		t.Errorf("envelope = %s", got)
	}
	got = mustPrint(t, output.NewList(nil, output.Page{}), output.FormatJSON)
	if !strings.Contains(got, `"data": []`) {
		t.Errorf("nil items = %s", got)
	}
	if strings.Contains(got, "cursor") {
		t.Errorf("empty cursor must be omitted: %s", got)
	}
}

func TestPrintList_JSONEnvelope(t *testing.T) {
	got, err := captureStdout(t, func() error {
		return output.PrintList([]item{{ID: "a"}}, output.Page{Cursor: "c1", HasMore: true}, output.FormatJSON, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Data []item `json:"data"`
		Page struct {
			Cursor  string `json:"cursor"`
			HasMore bool   `json:"hasMore"`
		} `json:"page"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, got)
	}
	if len(env.Data) != 1 || env.Page.Cursor != "c1" || !env.Page.HasMore {
		t.Errorf("envelope = %+v", env)
	}
}

func TestPrintList_TableUsesRowsAndHintsNextPage(t *testing.T) {
	type row struct{ Name string }
	var got string
	stderr := captureStderr(t, func() {
		got, _ = captureStdout(t, func() error {
			return output.PrintList([]item{{ID: "a"}}, output.Page{Cursor: "c1", HasMore: true}, output.FormatTable, []row{{Name: "pretty"}})
		})
	})
	if !strings.Contains(got, "NAME") || !strings.Contains(got, "pretty") {
		t.Errorf("table should use rows: %q", got)
	}
	if !strings.Contains(stderr, "--after c1") {
		t.Errorf("stderr hint = %q", stderr)
	}
}

func TestPrintList_TextPrintsItems(t *testing.T) {
	got, _ := captureStdout(t, func() error {
		return output.PrintList([]item{{ID: "a"}}, output.Page{}, output.FormatText, nil)
	})
	if !strings.Contains(got, "id: a") || strings.Contains(got, "hasMore") {
		t.Errorf("text list = %q", got)
	}
}

func TestPrintList_UnmarshalableItems(t *testing.T) {
	if _, err := captureStdout(t, func() error {
		return output.PrintList([]any{make(chan int)}, output.Page{}, output.FormatText, nil)
	}); err == nil {
		t.Error("expected an error")
	}
}

func TestFields_ProjectsObjectsListsAndArrays(t *testing.T) {
	withFields(t, "status", "id", "missing")
	if !output.HasFields() || len(output.Fields()) != 3 {
		t.Fatal("fields not set")
	}

	got := mustPrint(t, item{ID: "r1", Status: "OK", Count: 3}, output.FormatJSON)
	if strings.Contains(got, "count") || !strings.Contains(got, `"missing": null`) {
		t.Errorf("object projection = %s", got)
	}
	if strings.Index(got, `"status"`) > strings.Index(got, `"id"`) {
		t.Errorf("projection must follow --fields order: %s", got)
	}

	got = mustPrint(t, output.NewList([]item{{ID: "a", Count: 1}}, output.Page{HasMore: true, Cursor: "c"}), output.FormatJSON)
	if strings.Contains(got, "count") || !strings.Contains(got, `"hasMore": true`) {
		t.Errorf("list projection = %s", got)
	}

	got = mustPrint(t, []any{item{ID: "a"}, "scalar"}, output.FormatJSON)
	if strings.Contains(got, "count") || !strings.Contains(got, "scalar") {
		t.Errorf("array projection = %s", got)
	}

	if got = mustPrint(t, "scalar", output.FormatJSON); strings.TrimSpace(got) != `"scalar"` {
		t.Errorf("scalar projection = %s", got)
	}
}

func TestFields_TableIgnoresRows(t *testing.T) {
	withFields(t, "id")
	type row struct{ Name string }
	got, _ := captureStdout(t, func() error {
		return output.PrintList([]item{{ID: "a"}}, output.Page{}, output.FormatTable, []row{{Name: "pretty"}})
	})
	if strings.Contains(got, "pretty") || !strings.Contains(got, "ID") {
		t.Errorf("--fields must project the real items: %q", got)
	}
}

func TestPrintLine_NDJSON(t *testing.T) {
	withFields(t, "id")
	got, err := captureStdout(t, func() error { return output.PrintLine(item{ID: "a", Status: "x"}) })
	if err != nil {
		t.Fatal(err)
	}
	if got != "{\"id\":\"a\"}\n" {
		t.Errorf("PrintLine = %q", got)
	}
	if _, err := captureStdout(t, func() error { return output.PrintLine(make(chan int)) }); err == nil {
		t.Error("expected an error")
	}
}

func TestPrintError(t *testing.T) {
	info := output.ErrorInfo{Message: "boom", Code: "not_found", Status: 404, ExitCode: 5}
	got := captureStderr(t, func() { output.PrintError(info, output.FormatJSON) })
	var payload struct {
		Error output.ErrorInfo `json:"error"`
	}
	if err := json.Unmarshal([]byte(got), &payload); err != nil {
		t.Fatalf("stderr not JSON: %v\n%s", err, got)
	}
	if payload.Error != info {
		t.Errorf("payload = %+v", payload.Error)
	}
	if strings.Count(got, "\n") != 1 {
		t.Errorf("error JSON must be a single line: %q", got)
	}

	for _, f := range []output.Format{output.FormatText, output.FormatTable} {
		if got := captureStderr(t, func() { output.PrintError(info, f) }); got != "Error: boom\n" {
			t.Errorf("%s error = %q", f, got)
		}
	}

	got = captureStderr(t, func() { output.PrintError(output.ErrorInfo{Message: "x", ExitCode: 1}, output.FormatJSON) })
	if strings.Contains(got, "status") || strings.Contains(got, "code\"") {
		t.Errorf("empty code/status must be omitted: %s", got)
	}
}
