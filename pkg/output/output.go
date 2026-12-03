// Package output renders command results as JSON, text or tables.
//
// Every value is first normalised through encoding/json, so text and table
// output use the same camelCase keys as JSON and the global --fields
// projection applies to all three formats.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"text/tabwriter"
	"unicode"
)

// Format is an output format selected with -o/--output.
type Format string

const (
	FormatJSON  Format = "json"
	FormatText  Format = "text"
	FormatTable Format = "table"
)

// ParseFormat validates an --output value.
func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(strings.TrimSpace(s))); f {
	case FormatJSON, FormatText, FormatTable:
		return f, nil
	}
	return "", fmt.Errorf("unknown output format %q: use json, text or table", s)
}

var fields []string

// SetFields sets the global --fields projection; nil or empty disables it.
func SetFields(f []string) { fields = f }

// Fields returns the active --fields projection.
func Fields() []string { return fields }

// HasFields reports whether a --fields projection is active.
func HasFields() bool { return len(fields) > 0 }

// Page is the pagination block of a list envelope.
type Page struct {
	Cursor  string `json:"cursor,omitempty"`
	HasMore bool   `json:"hasMore"`
}

// List is the envelope every list command prints: {"data": [...], "page": {...}}.
type List struct {
	Data any  `json:"data"`
	Page Page `json:"page"`
}

// NewList wraps items in the list envelope; a nil slice becomes [].
func NewList(items any, page Page) List {
	v := reflect.ValueOf(items)
	if items == nil {
		items = []any{}
	} else if v.Kind() == reflect.Slice && v.IsNil() {
		items = reflect.MakeSlice(v.Type(), 0, 0).Interface()
	}
	return List{Data: items, Page: page}
}

// Print renders data in the requested format to stdout.
func Print(data any, format Format) error {
	if list, ok := data.(List); ok && format != FormatJSON {
		return printItems(list.Data, list.Page, format)
	}
	value, err := normalize(data)
	if err != nil {
		return err
	}
	return render(os.Stdout, project(value), format)
}

// PrintList prints items in the list envelope. In table format without
// --fields, rows (when non-nil) is rendered instead of the raw items so
// commands can choose friendlier columns.
func PrintList(items any, page Page, format Format, rows any) error {
	if format == FormatTable && rows != nil && !HasFields() {
		return printItems(rows, page, format)
	}
	return Print(NewList(items, page), format)
}

func printItems(items any, page Page, format Format) error {
	value, err := normalize(items)
	if err != nil {
		return err
	}
	if err := render(os.Stdout, project(value), format); err != nil {
		return err
	}
	if page.HasMore && page.Cursor != "" {
		fmt.Fprintf(os.Stderr, "More results: rerun with --after %s\n", page.Cursor)
	}
	return nil
}

// PrintLine writes data as one compact JSON line (NDJSON), applying --fields.
func PrintLine(data any) error {
	value, err := normalize(data)
	if err != nil {
		return err
	}
	b, err := json.Marshal(project(value))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, string(b))
	return err
}

// ErrorInfo is the structured error written to stderr.
type ErrorInfo struct {
	Message  string `json:"message"`
	Code     string `json:"code,omitempty"`
	Status   int    `json:"status,omitempty"`
	ExitCode int    `json:"exitCode"`
}

// PrintError writes an error to stderr: {"error": {...}} on one line in JSON
// format, or "Error: message" otherwise.
func PrintError(info ErrorInfo, format Format) {
	if format == FormatText || format == FormatTable {
		fmt.Fprintln(os.Stderr, "Error: "+info.Message)
		return
	}
	b, _ := json.Marshal(map[string]ErrorInfo{"error": info})
	fmt.Fprintln(os.Stderr, string(b))
}

func render(w io.Writer, value any, format Format) error {
	switch format {
	case FormatText:
		writeText(w, value)
		return nil
	case FormatTable:
		return writeTable(w, value)
	default:
		b, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	}
}

func writeText(w io.Writer, value any) {
	switch v := value.(type) {
	case *object:
		writeObject(w, v)
	case []any:
		for i, item := range v {
			if obj, ok := item.(*object); ok {
				if i > 0 {
					fmt.Fprintln(w)
				}
				writeObject(w, obj)
				continue
			}
			fmt.Fprintln(w, cell(item))
		}
	default:
		fmt.Fprintln(w, cell(value))
	}
}

func writeObject(w io.Writer, obj *object) {
	for _, k := range obj.keys {
		fmt.Fprintf(w, "%s: %s\n", k, cell(obj.vals[k]))
	}
}

func writeTable(w io.Writer, value any) error {
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		writeText(w, value)
		return nil
	}
	var headers []string
	seen := map[string]bool{}
	for _, item := range items {
		obj, ok := item.(*object)
		if !ok {
			writeText(w, value)
			return nil
		}
		for _, k := range obj.keys {
			if !seen[k] {
				seen[k] = true
				headers = append(headers, k)
			}
		}
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	labels := make([]string, len(headers))
	for i, h := range headers {
		labels[i] = headerLabel(h)
	}
	fmt.Fprintln(tw, strings.Join(labels, "\t"))
	for _, item := range items {
		obj := item.(*object)
		cells := make([]string, len(headers))
		for i, h := range headers {
			cells[i] = cell(obj.vals[h])
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// headerLabel turns "functionId" or "Function" into "FUNCTION_ID" / "FUNCTION".
func headerLabel(key string) string {
	var b strings.Builder
	runes := []rune(key)
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

// cell renders a scalar as plain text and anything nested as compact JSON.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return fmt.Sprint(x)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// project applies the --fields projection to an object, each item of an
// array, or each item of a list envelope's data.
func project(value any) any {
	if !HasFields() {
		return value
	}
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = projectItem(item)
		}
		return out
	case *object:
		if data, ok := v.vals["data"].([]any); ok && len(v.keys) == 2 && v.vals["page"] != nil {
			v.vals["data"] = project(data)
			return v
		}
		return projectItem(v)
	}
	return value
}

func projectItem(item any) any {
	obj, ok := item.(*object)
	if !ok {
		return item
	}
	out := &object{vals: make(map[string]any, len(fields))}
	for _, f := range fields {
		out.keys = append(out.keys, f)
		out.vals[f] = obj.vals[f]
	}
	return out
}

// object is a JSON object that remembers key order.
type object struct {
	keys []string
	vals map[string]any
}

func (o *object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := json.Marshal(o.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// normalize converts any value into ordered generic JSON (objects keep their
// field order; numbers stay exact).
func normalize(data any) (any, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return decodeValue(dec)
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			return decodeObject(dec)
		}
		return decodeArray(dec)
	default:
		return t, nil
	}
}

func decodeObject(dec *json.Decoder) (any, error) {
	obj := &object{vals: map[string]any{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		val, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		if _, dup := obj.vals[key]; !dup {
			obj.keys = append(obj.keys, key)
		}
		obj.vals[key] = val
	}
	_, err := dec.Token() // closing }
	return obj, err
}

func decodeArray(dec *json.Decoder) (any, error) {
	arr := []any{}
	for dec.More() {
		val, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		arr = append(arr, val)
	}
	_, err := dec.Token() // closing ]
	return arr, err
}
