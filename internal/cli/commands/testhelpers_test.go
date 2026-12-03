package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

func init() {
	// Wait loops poll every pollInterval; keep tests fast.
	pollInterval = time.Millisecond
}

const (
	testOutputJSON  = "json"
	testOutputTable = "table"
	testOutputText  = "text"
	testAppVersion  = "v0.0.0-test"
	testSigningKey  = "signkey-test-abcd"
	testFnID        = "fn-1"
	testAppID       = "app-1"
	testRunID       = "01RUN1"
	testEventID     = "01EVT1"
)

// recorder remembers every request a mock server received.
type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

type recordedRequest struct {
	Method string
	Path   string
	Query  map[string][]string
	Body   string
	Auth   string
}

func (r *recorder) add(req recordedRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
}

// all returns a copy of the recorded requests.
func (r *recorder) all() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.reqs...)
}

// last returns the most recent request, failing the test if there was none.
func (r *recorder) last(t *testing.T) recordedRequest {
	t.Helper()
	reqs := r.all()
	if len(reqs) == 0 {
		t.Fatal("no requests were made")
	}
	return reqs[len(reqs)-1]
}

// newMockServer serves handlers keyed by path ("/v2/runs") or by method and
// path ("POST /v2/runs/x/cancel"). A key ending in "*" matches any path with
// that prefix. Unmatched requests get a 404 and are logged. Every request is
// recorded; the request body is readable again inside handlers.
func newMockServer(t *testing.T, handlers map[string]http.HandlerFunc) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec.add(recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: string(body), Auth: r.Header.Get("Authorization")})

		for _, key := range []string{r.Method + " " + r.URL.Path, r.URL.Path} {
			if h, ok := handlers[key]; ok {
				h(w, r)
				return
			}
		}
		for key, h := range handlers {
			pattern := key
			if method, path, ok := strings.Cut(key, " "); ok {
				if method != r.Method {
					continue
				}
				pattern = path
			}
			if strings.HasSuffix(pattern, "*") && strings.HasPrefix(r.URL.Path, strings.TrimSuffix(pattern, "*")) {
				h(w, r)
				return
			}
		}
		t.Logf("unhandled request: %s %s", r.Method, r.URL.Path)
		jsonStatus(http.StatusNotFound, `{"errors":[{"code":"not_found","message":"not found"}]}`)(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// clearCredentialEnv blanks every env var the CLI reads credentials from.
func clearCredentialEnv(t *testing.T) {
	t.Helper()
	for _, v := range []string{
		"INNGEST_API_KEY", "INNGEST_SIGNING_KEY", "INNGEST_SIGNING_KEY_FALLBACK",
		"INNGEST_EVENT_KEY", "INNGEST_EVENT_API_BASE_URL",
	} {
		t.Setenv(v, "")
	}
}

// useTempConfig points config saves at a fresh temp file.
func useTempConfig(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + "/cli.json"
	t.Setenv("INNGEST_CLI_CONFIG", path)
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	return path
}

// setupCloudState configures state for cloud tests against srvURL, using a
// signing key (which works on both v1 and v2).
func setupCloudState(t *testing.T, srvURL string) {
	t.Helper()
	clearCredentialEnv(t)
	useTempConfig(t)
	state.Config = &config.Config{SigningKey: testSigningKey}
	state.Output = testOutputJSON
	state.APIBaseURL = srvURL
	state.DevServer = srvURL
	state.DevMode = false
	state.Env = ""
	state.AppVersion = testAppVersion
	state.Timeout = 5 * time.Second
	output.SetFields(nil)
	t.Cleanup(func() { output.SetFields(nil) })
}

// setupDevState configures state for dev-server tests against srvURL.
func setupDevState(t *testing.T, srvURL string) {
	t.Helper()
	setupCloudState(t, srvURL)
	state.DevMode = true
}

// setInteractive makes isInteractive report v for one test.
func setInteractive(t *testing.T, v bool) {
	t.Helper()
	old := isInteractiveFn
	isInteractiveFn = func() bool { return v }
	t.Cleanup(func() { isInteractiveFn = old })
}

// runCmd executes cmd with args and returns what it wrote to stdout.
func runCmd(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(context.Background())
	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	return out, err
}

// runCmdStderr is runCmd that also returns stderr.
func runCmdStderr(t *testing.T, cmd *cobra.Command, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	stderr = captureStderr(t, func() { stdout, err = runCmd(t, cmd, args...) })
	return stdout, stderr, err
}

// exitCode maps err to the CLI exit code.
func exitCode(err error) int {
	return clierr.ExitCode(context.Background(), err)
}

// requireExit fails unless err maps to exit code want.
func requireExit(t *testing.T, err error, want int) {
	t.Helper()
	if got := exitCode(err); got != want {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, want, err)
	}
}

// requireErrContains fails unless err is non-nil and mentions want.
func requireErrContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}

// decodeList parses the list envelope and returns its items and page.
func decodeList(t *testing.T, out string) ([]map[string]any, map[string]any) {
	t.Helper()
	var env struct {
		Data []map[string]any `json:"data"`
		Page map[string]any   `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("output is not a list envelope: %v\n%s", err, out)
	}
	if env.Data == nil || env.Page == nil {
		t.Fatalf("envelope missing data or page:\n%s", out)
	}
	return env.Data, env.Page
}

// decodeObject parses a single JSON object.
func decodeObject(t *testing.T, out string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(out), &obj); err != nil {
		t.Fatalf("output is not a JSON object: %v\n%s", err, out)
	}
	return obj
}

// decodeBody parses a recorded JSON request body.
func decodeBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("request body is not a JSON object: %v\n%s", err, body)
	}
	return obj
}

// jsonOK returns a handler that serves body as application/json with status 200.
func jsonOK(body string) http.HandlerFunc {
	return jsonStatus(http.StatusOK, body)
}

// jsonStatus returns a handler that serves body as application/json with status.
func jsonStatus(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// v2Unauthorized is the REST v2 body for a rejected credential.
const v2Unauthorized = `{"errors":[{"code":"authorization_header_missing","message":"authorization header missing or invalid"}]}`

// v2ServerError is the REST v2 body for a 5xx failure.
const v2ServerError = `{"errors":[{"code":"internal_error","message":"something went wrong"}]}`

// v2BadRequest is a REST v2 400 body. Prefer 4xx over 5xx for failing GETs in
// tests: GET 5xx responses are retried with real 1s/2s backoff.
const v2BadRequest = `{"errors":[{"code":"invalid_request","message":"bad request"}]}`

// v2NotFound is the REST v2 body for a missing resource.
const v2NotFound = `{"errors":[{"code":"not_found","message":"not found"}]}`

// captureStderr redirects os.Stderr to a pipe, runs fn, then returns what was written.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	return capturePipe(t, &os.Stderr, fn)
}

// captureStdout redirects os.Stdout to a pipe, runs fn, then returns what was written.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	return capturePipe(t, &os.Stdout, fn)
}

func capturePipe(t *testing.T, target **os.File, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating pipe: %v", err)
	}
	old := *target
	*target = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { *target = old }()
	fn()
	_ = w.Close()
	return <-done
}

// setStdin replaces os.Stdin with a pipe pre-loaded with input for the test's duration.
func setStdin(t *testing.T, input string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating pipe: %v", err)
	}
	if _, err := w.WriteString(input); err != nil {
		t.Fatalf("writing stdin: %v", err)
	}
	w.Close()

	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
	})
}

// setStdinClosed points os.Stdin at a closed pipe so reads fail.
func setStdinClosed(t *testing.T) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating pipe: %v", err)
	}
	w.Close()
	r.Close()

	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old })
}

// writeFile writes content to path, failing the test on error.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runCmdClosedStdout runs cmd with stdout pointed at a closed pipe, so any
// write fails; it exercises the output-error branches.
func runCmdClosedStdout(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating pipe: %v", err)
	}
	_ = r.Close()
	_ = w.Close()
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(context.Background())
	return cmd.Execute()
}
