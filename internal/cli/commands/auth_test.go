package commands

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/term"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
)

const (
	authAPIKey      = "ak-config-12345678"
	authEnvAPIKey   = "ak-env-1234567890"
	authEventKey    = "evt-config-key-1"
	authFallbackKey = "signkey-test-ffee"
	authEventPrompt = "Enter event key (optional, press Enter to skip): "
	authSignPrompt  = "Enter signing key: "
	authNotConfig   = "not configured"
	authAccountBody = `{"data":{"id":"acct-1","email":"a@example.com"}}`
)

// authSetup prepares login/logout tests: an empty config saved to a temp file,
// no credential env vars and no terminal.
func authSetup(t *testing.T) {
	t.Helper()
	setupCloudState(t, "http://127.0.0.1:1")
	state.Config = &config.Config{}
	setInteractive(t, false)
}

// authStubSecrets replaces readSecretFn with fn and records every prompt.
func authStubSecrets(t *testing.T, fn func(prompt string) (string, error)) *[]string {
	t.Helper()
	var prompts []string
	old := readSecretFn
	readSecretFn = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return fn(prompt)
	}
	t.Cleanup(func() { readSecretFn = old })
	return &prompts
}

// authNoPrompt fails the test if a secret prompt is shown.
func authNoPrompt(t *testing.T) {
	t.Helper()
	authStubSecrets(t, func(prompt string) (string, error) {
		t.Errorf("unexpected prompt %q", prompt)
		return "", nil
	})
}

// authSaved loads the config file the command wrote.
func authSaved(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("loading saved config: %v", err)
	}
	return cfg
}

// authBreakConfigPath points config saves under a regular file so MkdirAll fails.
func authBreakConfigPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir+"/file", "")
	t.Setenv("INNGEST_CLI_CONFIG", dir+"/file/cli.json")
	config.ResetForTest()
}

// authRequireNoFile fails if the config file was written.
func authRequireNoFile(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(os.Getenv("INNGEST_CLI_CONFIG")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config file should not have been written (stat err: %v)", err)
	}
}

// authLogin runs "auth login" and decodes its output.
func authLogin(t *testing.T, args ...string) map[string]any {
	t.Helper()
	got, err := runCmd(t, NewAuthCmd(), append([]string{"login"}, args...)...)
	if err != nil {
		t.Fatalf("login %v: %v", args, err)
	}
	return decodeObject(t, got)
}

// authStatus runs "auth status" and decodes its output.
func authStatus(t *testing.T) (map[string]any, error) {
	t.Helper()
	got, err := runCmd(t, NewAuthCmd(), "status")
	return decodeObject(t, got), err
}

func TestAuthCmd_SubcommandsAndHelp(t *testing.T) {
	cmd := NewAuthCmd()
	for _, name := range []string{"login", "logout", "status"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewAuthCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
}

func TestAuthLogin_SigningKeyFlag(t *testing.T) {
	authSetup(t)
	authNoPrompt(t)

	got, err := runCmd(t, NewAuthCmd(), "login", "--signing-key", "  "+testSigningKey+"  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, testSigningKey) {
		t.Errorf("output leaks the signing key: %s", got)
	}
	obj := decodeObject(t, got)
	want := map[string]any{"status": "authenticated", "signingKey": config.Redact(testSigningKey)}
	if len(obj) != len(want) || obj["status"] != want["status"] || obj["signingKey"] != want["signingKey"] {
		t.Errorf("output = %v, want %v", obj, want)
	}
	if saved := authSaved(t); saved.SigningKey != testSigningKey || saved.APIKey != "" || saved.EventKey != "" {
		t.Errorf("saved = %+v", saved)
	}
}

func TestAuthLogin_SigningKeyFromEnv(t *testing.T) {
	authSetup(t)
	authNoPrompt(t)
	t.Setenv("INNGEST_SIGNING_KEY", "signkey-prod-aabb")

	obj := authLogin(t)
	if obj["signingKey"] != config.Redact("signkey-prod-aabb") {
		t.Errorf("output = %v", obj)
	}
	if authSaved(t).SigningKey != "signkey-prod-aabb" {
		t.Errorf("env signing key not saved: %+v", authSaved(t))
	}
}

func TestAuthLogin_RawHexSigningKey(t *testing.T) {
	authSetup(t)
	authLogin(t, "--signing-key", "ABCDEF0123456789")
	if authSaved(t).SigningKey != "ABCDEF0123456789" {
		t.Errorf("saved = %+v", authSaved(t))
	}
}

func TestAuthLogin_APIKeyFlagMakesSigningKeyOptional(t *testing.T) {
	authSetup(t)
	authNoPrompt(t)

	obj := authLogin(t, "--api-key", " "+authAPIKey+" ")
	if len(obj) != 2 || obj["status"] != "authenticated" || obj["apiKey"] != config.Redact(authAPIKey) {
		t.Errorf("output = %v", obj)
	}
	if saved := authSaved(t); saved.APIKey != authAPIKey || saved.SigningKey != "" {
		t.Errorf("saved = %+v", saved)
	}
}

func TestAuthLogin_APIKeyFromEnv(t *testing.T) {
	authSetup(t)
	authNoPrompt(t)
	t.Setenv("INNGEST_API_KEY", "  "+authEnvAPIKey+"\n")

	obj := authLogin(t)
	if obj["apiKey"] != config.Redact(authEnvAPIKey) || obj["signingKey"] != nil {
		t.Errorf("output = %v", obj)
	}
	if authSaved(t).APIKey != authEnvAPIKey {
		t.Errorf("saved = %+v", authSaved(t))
	}
}

func TestAuthLogin_APIKeyWithSigningKey(t *testing.T) {
	authSetup(t)

	_, err := runCmd(t, NewAuthCmd(), "login", "--api-key", authAPIKey, "--signing-key", "bad-key")
	requireErrContains(t, err, "signkey-")
	requireErrContains(t, err, "invalid signing key")
	authRequireNoFile(t)

	obj := authLogin(t, "--api-key", authAPIKey, "--signing-key", testSigningKey)
	if obj["apiKey"] != config.Redact(authAPIKey) || obj["signingKey"] != config.Redact(testSigningKey) {
		t.Errorf("output = %v", obj)
	}
	if saved := authSaved(t); saved.APIKey != authAPIKey || saved.SigningKey != testSigningKey {
		t.Errorf("saved = %+v", saved)
	}
}

func TestAuthLogin_MissingSigningKeyNonInteractive(t *testing.T) {
	authSetup(t)
	authNoPrompt(t)

	_, err := runCmd(t, NewAuthCmd(), "login")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "signing key required")
	authRequireNoFile(t)
}

func TestAuthLogin_InvalidSigningKey(t *testing.T) {
	authSetup(t)
	for key, want := range map[string]string{
		"bad-key":          "signkey-",
		"signkey-test-abc": "even length",
		"signkey-test":     "signkey-{env}-{hex}",
		"   ":              "cannot be empty",
	} {
		_, err := runCmd(t, NewAuthCmd(), "login", "--signing-key", key)
		requireExit(t, err, clierr.ExitUsage)
		requireErrContains(t, err, "invalid signing key")
		requireErrContains(t, err, want)
	}
	authRequireNoFile(t)
}

func TestAuthLogin_InteractivePrompts(t *testing.T) {
	authSetup(t)
	setInteractive(t, true)
	prompts := authStubSecrets(t, func(prompt string) (string, error) {
		if prompt == authSignPrompt {
			return "  signkey-test-1a2b  ", nil
		}
		return "  evt-interactive-key  ", nil
	})

	obj := authLogin(t)
	if strings.Join(*prompts, "|") != authSignPrompt+"|"+authEventPrompt {
		t.Errorf("prompts = %q", *prompts)
	}
	if obj["signingKey"] != config.Redact("signkey-test-1a2b") || obj["eventKey"] != config.Redact("evt-interactive-key") {
		t.Errorf("output = %v", obj)
	}
	if saved := authSaved(t); saved.SigningKey != "signkey-test-1a2b" || saved.EventKey != "evt-interactive-key" {
		t.Errorf("saved = %+v", saved)
	}
}

func TestAuthLogin_InteractiveSigningKeyErrors(t *testing.T) {
	authSetup(t)
	setInteractive(t, true)

	authStubSecrets(t, func(string) (string, error) { return "", errors.New("terminal gone") })
	_, err := runCmd(t, NewAuthCmd(), "login")
	requireErrContains(t, err, "terminal gone")

	authStubSecrets(t, func(string) (string, error) { return "zz", nil })
	_, err = runCmd(t, NewAuthCmd(), "login")
	requireErrContains(t, err, "invalid signing key")
	authRequireNoFile(t)
}

func TestAuthLogin_InteractiveEventKeyOptional(t *testing.T) {
	authSetup(t)
	setInteractive(t, true)

	prompts := authStubSecrets(t, func(string) (string, error) { return "", nil })
	obj := authLogin(t, "--signing-key", testSigningKey)
	if len(*prompts) != 1 || (*prompts)[0] != authEventPrompt {
		t.Errorf("prompts = %q", *prompts)
	}
	if _, ok := obj["eventKey"]; ok {
		t.Errorf("skipped event key must not be reported: %v", obj)
	}

	// A failed optional prompt is ignored.
	authStubSecrets(t, func(string) (string, error) { return "", errors.New("no tty") })
	if obj := authLogin(t, "--api-key", authAPIKey); obj["eventKey"] != nil {
		t.Errorf("output = %v", obj)
	}
	if saved := authSaved(t); saved.EventKey != "" || saved.APIKey != authAPIKey || saved.SigningKey != testSigningKey {
		t.Errorf("saved = %+v", saved)
	}
}

func TestAuthLogin_EventKeyFlagAndEnv(t *testing.T) {
	authSetup(t)
	setInteractive(t, true)
	authNoPrompt(t)

	obj := authLogin(t, "--signing-key", testSigningKey, "--event-key", " evt-flag-key-1 ")
	if obj["eventKey"] != config.Redact("evt-flag-key-1") || authSaved(t).EventKey != "evt-flag-key-1" {
		t.Errorf("flag: output = %v saved = %+v", obj, authSaved(t))
	}

	t.Setenv("INNGEST_EVENT_KEY", "evt-env-key-22")
	obj = authLogin(t, "--signing-key", testSigningKey)
	if obj["eventKey"] != config.Redact("evt-env-key-22") || authSaved(t).EventKey != "evt-env-key-22" {
		t.Errorf("env: output = %v saved = %+v", obj, authSaved(t))
	}

	authLogin(t, "--signing-key", testSigningKey, "--event-key", "evt-flag-wins-3")
	if authSaved(t).EventKey != "evt-flag-wins-3" {
		t.Errorf("flag must win over env: %+v", authSaved(t))
	}
}

func TestAuthLogin_SigningKeyFallback(t *testing.T) {
	authSetup(t)

	obj := authLogin(t, "--signing-key", testSigningKey, "--signing-key-fallback", " "+authFallbackKey+" ")
	if obj["signingKeyFallback"] != config.Redact(authFallbackKey) || authSaved(t).SigningKeyFallback != authFallbackKey {
		t.Errorf("flag: output = %v saved = %+v", obj, authSaved(t))
	}

	t.Setenv("INNGEST_SIGNING_KEY_FALLBACK", "signkey-test-0099")
	authLogin(t, "--api-key", authAPIKey)
	if authSaved(t).SigningKeyFallback != "signkey-test-0099" {
		t.Errorf("env fallback not saved: %+v", authSaved(t))
	}

	_, err := runCmd(t, NewAuthCmd(), "login", "--api-key", authAPIKey, "--signing-key-fallback", "bad-fallback")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "invalid signing key fallback")
	if authSaved(t).SigningKeyFallback != "signkey-test-0099" {
		t.Errorf("a rejected fallback must not be saved: %+v", authSaved(t))
	}
}

func TestAuthLogin_SaveError(t *testing.T) {
	authSetup(t)
	authBreakConfigPath(t)

	_, err := runCmd(t, NewAuthCmd(), "login", "--signing-key", testSigningKey)
	requireErrContains(t, err, "saving config")
}

func TestAuthLogout(t *testing.T) {
	authSetup(t)
	state.Config = &config.Config{
		APIKey: authAPIKey, SigningKey: testSigningKey, SigningKeyFallback: authFallbackKey,
		EventKey: authEventKey, ActiveEnv: "staging",
	}

	got, err := runCmd(t, NewAuthCmd(), "logout")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); obj["status"] != "logged_out" || obj["message"] != "Credentials cleared" {
		t.Errorf("output = %v", obj)
	}
	want := config.Config{ActiveEnv: "staging"}
	if saved := authSaved(t); *saved != want {
		t.Errorf("saved = %+v, want only the non-credential settings", saved)
	}
	if *state.Config != want {
		t.Errorf("state.Config = %+v", state.Config)
	}
}

func TestAuthLogout_SaveError(t *testing.T) {
	authSetup(t)
	state.Config = &config.Config{SigningKey: testSigningKey}
	authBreakConfigPath(t)

	_, err := runCmd(t, NewAuthCmd(), "logout")
	requireErrContains(t, err, "saving config")
}

func TestAuthStatus_ConfigCredentials(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account": jsonOK(authAccountBody)})
	setupCloudState(t, srv.URL)
	state.Env = "staging"
	state.Config = &config.Config{
		APIKey: authAPIKey, SigningKey: testSigningKey, SigningKeyFallback: authFallbackKey, EventKey: authEventKey,
	}

	obj, err := authStatus(t)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"authenticated": true, "environment": "staging", "apiBaseUrl": srv.URL, "devServerUrl": srv.URL,
		"apiKey": config.Redact(authAPIKey), "apiKeySource": sourceConfig,
		"signingKey": config.Redact(testSigningKey), "signingKeySource": sourceConfig,
		"signingKeyFallback": config.Redact(authFallbackKey), "signingKeyFallbackSource": sourceConfig,
		"eventKey": config.Redact(authEventKey), "eventKeySource": sourceConfig,
		"customApiUrl": true, "apiValidation": "ok", "apiValidationDetail": "credential accepted",
	}
	if len(obj) != len(want) {
		t.Errorf("status has %d fields, want %d: %v", len(obj), len(want), obj)
	}
	for k, v := range want {
		if obj[k] != v {
			t.Errorf("%s = %v, want %v", k, obj[k], v)
		}
	}
	req := rec.last(t)
	if len(rec.all()) != 1 || req.Method != http.MethodGet || req.Path != "/v2/account" || req.Auth != "Bearer "+authAPIKey {
		t.Errorf("credential check request = %+v", req)
	}
}

func TestAuthStatus_EnvSources(t *testing.T) {
	srv, rec := newMockServer(t, map[string]http.HandlerFunc{"GET /v2/account": jsonOK(authAccountBody)})
	setupCloudState(t, srv.URL)
	state.Config = &config.Config{SigningKey: testSigningKey}
	t.Setenv("INNGEST_API_KEY", authEnvAPIKey)
	t.Setenv("INNGEST_SIGNING_KEY", "signkey-test-0011")
	t.Setenv("INNGEST_EVENT_KEY", "evt-env-key-22")

	obj, err := authStatus(t)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"apiKey": config.Redact(authEnvAPIKey), "apiKeySource": "env (INNGEST_API_KEY)",
		"signingKey":       config.Redact("signkey-test-0011"),
		"signingKeySource": "env (INNGEST_SIGNING_KEY; overrides config)",
		"eventKey":         config.Redact("evt-env-key-22"), "eventKeySource": "env (INNGEST_EVENT_KEY)",
		"signingKeyFallback": authNotConfig, "apiValidation": "ok",
	}
	for k, v := range want {
		if obj[k] != v {
			t.Errorf("%s = %v, want %v", k, obj[k], v)
		}
	}
	if _, ok := obj["signingKeyFallbackSource"]; ok {
		t.Errorf("a missing key must have no source: %v", obj)
	}
	if rec.last(t).Auth != "Bearer "+authEnvAPIKey {
		t.Errorf("INNGEST_API_KEY must be the credential, got %q", rec.last(t).Auth)
	}
}

func TestAuthStatus_InsufficientScopeStillOK(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonStatus(http.StatusForbidden, `{"errors":[{"code":"insufficient_scope","message":"missing scope account:read"}]}`),
	})
	setupCloudState(t, srv.URL)

	obj, err := authStatus(t)
	if err != nil {
		t.Fatal(err)
	}
	if obj["authenticated"] != true || obj["apiValidation"] != "ok" {
		t.Errorf("status = %v", obj)
	}
	if detail, _ := obj["apiValidationDetail"].(string); !strings.Contains(detail, "account scope") {
		t.Errorf("detail = %q", detail)
	}
}

func TestAuthStatus_RejectedCredential(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonStatus(http.StatusUnauthorized, v2Unauthorized),
	})
	setupCloudState(t, srv.URL)

	obj, err := authStatus(t)
	requireExit(t, err, clierr.ExitAuth)
	if obj["authenticated"] != false || obj["apiValidation"] != "failed" || obj["signingKeySource"] != sourceConfig {
		t.Errorf("status = %v", obj)
	}
	if msg, _ := obj["apiValidationError"].(string); msg != err.Error() || !strings.Contains(msg, "authorization_header_missing") {
		t.Errorf("apiValidationError = %q, err = %v", msg, err)
	}
	if _, ok := obj["apiValidationDetail"]; ok {
		t.Errorf("a failed check has no detail: %v", obj)
	}
}

func TestAuthStatus_ForbiddenOtherCodeFails(t *testing.T) {
	srv, _ := newMockServer(t, map[string]http.HandlerFunc{
		"GET /v2/account": jsonStatus(http.StatusForbidden, `{"errors":[{"code":"forbidden","message":"key revoked"}]}`),
	})
	setupCloudState(t, srv.URL)

	obj, err := authStatus(t)
	requireExit(t, err, clierr.ExitAuth)
	requireErrContains(t, err, "key revoked")
	if obj["apiValidation"] != "failed" || obj["authenticated"] != false {
		t.Errorf("status = %v", obj)
	}
}

func TestAuthStatus_NoCheck(t *testing.T) {
	srv, rec := newMockServer(t, nil)

	t.Run("dev mode", func(t *testing.T) {
		setupDevState(t, srv.URL)
		obj, err := authStatus(t)
		if err != nil {
			t.Fatal(err)
		}
		if obj["authenticated"] != true || obj["apiValidation"] != nil {
			t.Errorf("status = %v", obj)
		}
	})

	t.Run("no credential", func(t *testing.T) {
		setupCloudState(t, config.DefaultAPIBaseURL)
		state.Config = &config.Config{EventKey: authEventKey}
		obj, err := authStatus(t)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"apiKey", "signingKey", "signingKeyFallback"} {
			if obj[k] != authNotConfig || obj[k+"Source"] != nil {
				t.Errorf("%s = %v (source %v)", k, obj[k], obj[k+"Source"])
			}
		}
		if obj["authenticated"] != false || obj["apiValidation"] != nil || obj["customApiUrl"] != nil ||
			obj["apiBaseUrl"] != config.DefaultAPIBaseURL || obj["eventKeySource"] != sourceConfig {
			t.Errorf("status = %v", obj)
		}
	})

	if n := len(rec.all()); n != 0 {
		t.Errorf("no credential check expected, got %d requests", n)
	}
}

func TestAuthStatus_PrintError(t *testing.T) {
	setupCloudState(t, config.DefaultAPIBaseURL)
	state.Config = &config.Config{}

	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	old := os.Stdout
	os.Stdout = closed
	defer func() { os.Stdout = old }()

	cmd := NewAuthCmd()
	cmd.SetArgs([]string{"status"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(context.Background())
	err = cmd.Execute()
	os.Stdout = old
	if !errors.Is(err, os.ErrClosed) {
		t.Errorf("err = %v, want the stdout write error", err)
	}
}

func TestAuthKeySource(t *testing.T) {
	for _, tc := range []struct{ env, cfg, want string }{
		{"e", "c", "env (VAR; overrides config)"},
		{"e", "", "env (VAR)"},
		{"", "c", sourceConfig},
		{"", "", ""},
	} {
		if got := keySource(tc.env, tc.cfg, "VAR"); got != tc.want {
			t.Errorf("keySource(%q, %q) = %q, want %q", tc.env, tc.cfg, got, tc.want)
		}
	}
}

func TestValidateSigningKey(t *testing.T) {
	for _, key := range []string{testSigningKey, "signkey-prod-ABCDEF12", "signkey-branch-00", "abcdef0123456789", "AB"} {
		if err := validateSigningKey(key); err != nil {
			t.Errorf("validateSigningKey(%q) = %v, want nil", key, err)
		}
	}
	for key, want := range map[string]string{
		"":                 "cannot be empty",
		"signkey-prod":     "signkey-{env}-{hex}",
		"signkey-prod-":    "signkey-{env}-{hex}",
		"signkey-prod-abc": "even length",
		"signkey-a-b-cd":   "not valid hex",
		"signkey-prod-zz":  "not valid hex",
		"abc":              "hex string with even length",
		"not-hex-string!!": "valid hex string",
	} {
		err := validateSigningKey(key)
		requireErrContains(t, err, want)
	}
}

func TestReadSecret_Default(t *testing.T) {
	old := termReadPasswordFn
	t.Cleanup(func() { termReadPasswordFn = old })

	var fd int
	termReadPasswordFn = func(f int) ([]byte, error) {
		fd = f
		return []byte("  my-secret \n"), nil
	}
	var got string
	var err error
	stderr := captureStderr(t, func() { got, err = readSecret("Secret: ") })
	if err != nil || got != "my-secret" {
		t.Errorf("readSecret = %q, %v", got, err)
	}
	if stderr != "Secret: \n" || fd != int(syscall.Stdin) { //nolint:unconvert // required for Windows compatibility
		t.Errorf("stderr = %q, fd = %d", stderr, fd)
	}

	termReadPasswordFn = func(int) ([]byte, error) { return nil, errors.New("not a terminal") }
	_ = captureStderr(t, func() { _, err = defaultReadSecret("Secret: ") })
	requireErrContains(t, err, "failed to read input: not a terminal")
}

func TestReadSecret_IsInteractiveDefault(t *testing.T) {
	if got, want := isInteractive(), term.IsTerminal(int(syscall.Stdin)); got != want { //nolint:unconvert // required for Windows compatibility
		t.Errorf("isInteractive() = %v, want %v", got, want)
	}
}

func TestAuthLogin_BlankEventKeyKeepsSavedKey(t *testing.T) {
	setupCloudState(t, "http://127.0.0.1:1")
	setInteractive(t, false)
	state.Config = &config.Config{EventKey: "saved-event-key"}
	if _, err := runCmd(t, NewAuthCmd(), "login", "--signing-key", testSigningKey, "--event-key", "   "); err != nil {
		t.Fatal(err)
	}
	if state.Config.EventKey != "saved-event-key" {
		t.Errorf("event key = %q; a blank --event-key must not erase the saved one", state.Config.EventKey)
	}
}
