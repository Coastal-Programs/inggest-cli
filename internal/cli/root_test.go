package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

func TestNewRootCmd_HasAllSubcommands(t *testing.T) {
	cmd := newRootCmd()

	expected := []string{
		"auth", "version", "config", "dev", "events",
		"functions", "runs", "env", "health", "metrics", "backlog",
		"apps", "api", "cancellations", "signals", "keys", "webhooks",
		"account", "insights", "sessions", "experiments", "commands",
	}

	subs := cmd.Commands()
	got := make(map[string]bool, len(subs))
	for _, c := range subs {
		got[c.Name()] = true
	}

	for _, name := range expected {
		if !got[name] {
			t.Errorf("missing subcommand %q", name)
		}
	}
}

func TestNewRootCmd_GlobalFlags(t *testing.T) {
	cmd := newRootCmd()

	expectedFlags := []string{"output", "fields", "env", "api-url", "dev", "dev-url", "timeout"}
	for _, name := range expectedFlags {
		if cmd.PersistentFlags().Lookup(name) == nil {
			t.Errorf("missing persistent flag %q", name)
		}
	}
}

func TestNewRootCmd_DefaultOutput(t *testing.T) {
	cmd := newRootCmd()

	f := cmd.PersistentFlags().Lookup("output")
	if f == nil {
		t.Fatal("output flag not found")
	}
	if f.DefValue != "json" {
		t.Errorf("expected default output %q, got %q", "json", f.DefValue)
	}
}

func TestNewRootCmd_HelpOutput(t *testing.T) {
	// Running with no args should show help and return no error.
	// We need a valid config so PersistentPreRunE succeeds.
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "cli.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	cmd := newRootCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Errorf("expected no error, got %v", err)
	}
}

func TestExecute_SetsVersion(t *testing.T) {
	// Provide a valid config so PersistentPreRunE won't fail.
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "cli.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	// Reset before test
	state.AppVersion = ""

	if code := Execute("v1.2.3"); code != clierr.ExitOK {
		t.Fatalf("Execute returned exit code %d", code)
	}
	if state.AppVersion != "v1.2.3" {
		t.Errorf("expected AppVersion %q, got %q", "v1.2.3", state.AppVersion)
	}
}

// TestExecute_BadCredentialExitsAuth guards the contract that a rejected key
// never yields exit 0 (agents and CI branch on this).
func TestExecute_BadCredentialExitsAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"code":"authorization_header_missing","message":"authorization header missing or invalid"}]}`))
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "cli.json")
	if err := os.WriteFile(cfgPath, []byte(`{"signing_key":"signkey-test-abcd"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)
	t.Setenv("INNGEST_SIGNING_KEY", "")
	t.Setenv("INNGEST_API_KEY", "")

	cmd := newRootCmd()
	cmd.SetArgs([]string{"env", "list", "--api-url", srv.URL})
	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("expected an error for a rejected credential")
	}
	if got := clierr.ExitCode(context.Background(), err); got != clierr.ExitAuth {
		t.Errorf("exit code = %d, want %d (err: %v)", got, clierr.ExitAuth, err)
	}
}

func TestNewRootCmd_PersistentPreRunE(t *testing.T) {
	// Write a config file with known values.
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "cli.json")

	cfg := config.Config{
		ActiveEnv:    "staging",
		APIBaseURL:   "https://custom-api.example.com",
		DevServerURL: "http://localhost:9999",
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	// Reset state
	state.Env = ""
	state.APIBaseURL = ""
	state.DevServer = ""

	cmd := newRootCmd()
	// Execute with no args triggers PersistentPreRunE via help.
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}

	// Config values should have been resolved into state.
	if state.Env != "staging" {
		t.Errorf("expected Env %q, got %q", "staging", state.Env)
	}
	if state.APIBaseURL != "https://custom-api.example.com" {
		t.Errorf("expected APIBaseURL %q, got %q", "https://custom-api.example.com", state.APIBaseURL)
	}
	if state.DevServer != "http://localhost:9999" {
		t.Errorf("expected DevServer %q, got %q", "http://localhost:9999", state.DevServer)
	}
}

// TestNewRootCmd_FlagsOverrideConfig covers the flag-precedence branches in
// PersistentPreRunE: --env, --api-url and --dev-url must each beat the value
// resolved from the config file.
func TestNewRootCmd_FlagsOverrideConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "cli.json")
	cfg := config.Config{
		ActiveEnv:       "staging",
		APIBaseURL:      "config-api.example.com",
		DevServerURL:    "localhost:9999",
		EventAPIBaseURL: "config-events.example.com",
	}
	t.Setenv("INNGEST_EVENT_API_BASE_URL", "https://events.example.com/proxy")
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	state.Env = ""
	state.APIBaseURL = ""
	state.DevServer = ""

	cmd := newRootCmd()
	cmd.SetArgs([]string{
		"--env", "flag-env",
		"--api-url", "https://flag-api.example.com",
		"--dev-url", "http://localhost:1234",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}

	if state.Env != "flag-env" {
		t.Errorf("--env should win over config: got %q, want %q", state.Env, "flag-env")
	}
	if state.APIBaseURL != "https://flag-api.example.com" {
		t.Errorf("--api-url should win over config: got %q", state.APIBaseURL)
	}
	if state.DevServer != "http://localhost:1234" {
		t.Errorf("--dev-url should win over config: got %q", state.DevServer)
	}
}

// TestNewRootCmd_PersistentPreRunE_ConfigLoadError covers the branch where
// config.Load() fails: a malformed config file must abort the command rather
// than run it against half-resolved state.
func TestNewRootCmd_PersistentPreRunE_ConfigLoadError(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "cli.json")
	if err := os.WriteFile(cfgPath, []byte("{not valid json"), 0o600); err != nil {
		t.Fatal(err)
	}

	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"version"})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected an error when the config file is malformed")
	}
}

// TestExecute_ErrorPathReturnsExitCode covers the failure tail of Execute:
// the error is reported and mapped to a non-zero exit code.
func TestExecute_ErrorPathReturnsExitCode(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "cli.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)

	// Execute reads the command line from os.Args.
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{"inngest", "no-such-command"}

	// Silence the error report so the suite output stays clean.
	origStderr := os.Stderr
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = devNull
	t.Cleanup(func() {
		os.Stderr = origStderr
		_ = devNull.Close()
	})

	code := Execute("v0.0.0-test")
	if code != clierr.ExitUsage {
		t.Fatalf("exit code = %d, want %d for an unknown command", code, clierr.ExitUsage)
	}
}

// useTempConfig points the CLI at an empty config file for one test.
func useTempConfig(t *testing.T) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "cli.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	t.Setenv("INNGEST_CLI_CONFIG", cfgPath)
}

// runRoot executes the root command with args and returns the error.
func runRoot(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newRootCmd()
	cmd.SetArgs(args)
	t.Cleanup(func() { output.SetFields(nil) })
	return cmd.ExecuteContext(context.Background())
}

func TestUsageErrorsExitThree(t *testing.T) {
	useTempConfig(t)
	cases := map[string][]string{
		"unknown output format": {"-o", "yaml", "version"},
		"unknown flag":          {"version", "--no-such-flag"},
		"bad flag value":        {"--timeout", "soon", "version"},
		"unknown command":       {"no-such-command"},
		"unknown subcommand":    {"runs", "bogus"},
		"wrong arg count":       {"runs", "get"},
		"missing required flag": {"apps", "sync", "my-app"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			err := runRoot(t, args...)
			if got := clierr.ExitCode(context.Background(), err); got != clierr.ExitUsage {
				t.Errorf("exit code = %d, want %d (err: %v)", got, clierr.ExitUsage, err)
			}
		})
	}
}

func TestInvalidBaseURLsExitThree(t *testing.T) {
	cases := []struct {
		source, value, configJSON, eventEnv string
		flags                               []string
	}{
		{source: "--api-url", value: "localhost:1", flags: []string{"--api-url", "localhost:1"}},
		{source: "--dev-url", value: "ftp://localhost", flags: []string{"--dev-url", "ftp://localhost"}},
		{source: "api_base_url", value: "https:///v2", configJSON: `{"api_base_url":"https:///v2"}`},
		{source: "dev_server_url", value: "http://:8288", configJSON: `{"dev_server_url":"http://:8288"}`},
		{source: "event_api_base_url", value: "https://%zz", configJSON: `{"event_api_base_url":"https://%zz"}`},
		{
			source: "INNGEST_EVENT_API_BASE_URL", value: "//events.example.com",
			configJSON: `{"event_api_base_url":"https://events.example.com"}`, eventEnv: "//events.example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			useTempConfig(t)
			t.Setenv("INNGEST_EVENT_API_BASE_URL", tc.eventEnv)
			if tc.configJSON != "" {
				if err := os.WriteFile(os.Getenv("INNGEST_CLI_CONFIG"), []byte(tc.configJSON), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			err := runRoot(t, append(tc.flags, "version")...)
			if got := clierr.ExitCode(context.Background(), err); got != clierr.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err: %v)", got, clierr.ExitUsage, err)
			}
			want := fmt.Sprintf("invalid %s %q: use https://host", tc.source, tc.value)
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}

func TestConfigSet_RepairsInvalidSavedURLs(t *testing.T) {
	useTempConfig(t)
	t.Setenv("INNGEST_EVENT_API_BASE_URL", "")
	path := os.Getenv("INNGEST_CLI_CONFIG")
	if err := os.WriteFile(path, []byte(`{"api_base_url":"broken","dev_server_url":"broken","event_api_base_url":"broken"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runRoot(t, "env", "list")
	if got := clierr.ExitCode(context.Background(), err); got != clierr.ExitUsage {
		t.Fatalf("env list with invalid URL: exit %d, want %d", got, clierr.ExitUsage)
	}
	for _, key := range []string{"api_base_url", "dev_server_url", "event_api_base_url"} {
		if err := runRoot(t, "config", "set", key, "https://example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if err := runRoot(t, "version"); err != nil {
		t.Fatalf("after repairing URLs: %v", err)
	}
}

func TestFieldsFlagSetsProjection(t *testing.T) {
	useTempConfig(t)
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--fields", " id, ,status ", "version"})
	t.Cleanup(func() { output.SetFields(nil) })
	stdout := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	got := output.Fields()
	if len(got) != 2 || got[0] != "id" || got[1] != "status" {
		t.Errorf("fields = %q", got)
	}
	if !strings.Contains(stdout, `"id": null`) {
		t.Errorf("projection not applied: %s", stdout)
	}
}

func TestReportError(t *testing.T) {
	outputFormat = "json"
	stderr := captureStderr(t, func() {
		if code := reportError(context.Background(), clierr.Usagef("bad --limit")); code != clierr.ExitUsage {
			t.Errorf("code = %d", code)
		}
	})
	var payload struct {
		Error output.ErrorInfo `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &payload); err != nil {
		t.Fatalf("stderr not JSON: %v (%q)", err, stderr)
	}
	if payload.Error.Code != "usage" || payload.Error.ExitCode != clierr.ExitUsage || payload.Error.Message != "bad --limit" {
		t.Errorf("payload = %+v", payload.Error)
	}

	outputFormat = "text"
	stderr = captureStderr(t, func() { reportError(context.Background(), errors.New("boom")) })
	if stderr != "Error: boom\n" {
		t.Errorf("text error = %q", stderr)
	}

	// An invalid -o value still reports the error as JSON.
	outputFormat = "yaml"
	stderr = captureStderr(t, func() { reportError(context.Background(), errors.New("boom")) })
	if !strings.HasPrefix(stderr, `{"error":`) {
		t.Errorf("fallback error = %q", stderr)
	}
	outputFormat = "json"
}

// captureStderr redirects os.Stderr while fn runs.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	return capture(t, &os.Stderr, fn)
}

// captureStdout redirects os.Stdout while fn runs.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	return capture(t, &os.Stdout, fn)
}

func capture(t *testing.T, target **os.File, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := *target
	*target = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	*target = old
	return <-done
}
