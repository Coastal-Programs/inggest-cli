package commands

import (
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
	"github.com/Coastal-Programs/inggest-cli/internal/common/config"
)

const (
	configTestEventKey = "evt-config-key-99"
	configTestAPIKey   = "ak-config-abcdef12"
	configTestEnvKey   = "signkey-env-0011"
)

// configSetup prepares config tests: a temp config file and no credential env vars.
func configSetup(t *testing.T, cfg *config.Config) {
	t.Helper()
	setupCloudState(t, "http://127.0.0.1:1")
	state.Config = cfg
}

// configShow runs "config show" and indexes the entries by key.
func configShow(t *testing.T) (map[string]map[string]any, []string) {
	t.Helper()
	got, err := runCmd(t, NewConfigCmd(), "show")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := decodeList(t, got)
	byKey := map[string]map[string]any{}
	order := make([]string, len(items))
	for i, item := range items {
		key, _ := item["key"].(string)
		byKey[key] = item
		order[i] = key
	}
	return byKey, order
}

// configRequireEntry checks one {key,value,source} entry.
func configRequireEntry(t *testing.T, entry map[string]any, value, source string) {
	t.Helper()
	if entry["value"] != value || entry["source"] != source {
		t.Errorf("%v = %v (%v), want %q (%q)", entry["key"], entry["value"], entry["source"], value, source)
	}
}

// configGet runs "config get" and decodes the entry.
func configGet(t *testing.T, args ...string) map[string]any {
	t.Helper()
	got, err := runCmd(t, NewConfigCmd(), append([]string{"get"}, args...)...)
	if err != nil {
		t.Fatalf("get %v: %v", args, err)
	}
	return decodeObject(t, got)
}

// configSet runs "config set" and decodes the result.
func configSet(t *testing.T, key, value string) map[string]any {
	t.Helper()
	got, err := runCmd(t, NewConfigCmd(), "set", key, value)
	if err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
	return decodeObject(t, got)
}

// configSaved loads the config file written by the command.
func configSaved(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("loading saved config: %v", err)
	}
	return cfg
}

func TestConfigCmd_SubcommandsAndHelp(t *testing.T) {
	cmd := NewConfigCmd()
	for _, name := range []string{"show", "get", "set", "path"} {
		if sub, _, err := cmd.Find([]string{name}); err != nil || sub.Name() != name {
			t.Errorf("expected subcommand %q", name)
		}
	}
	if _, err := runCmd(t, NewConfigCmd()); err != nil {
		t.Errorf("bare group should print help: %v", err)
	}
	if got := strings.Join(configKeyNames(), ","); got != "api_key,signing_key,signing_key_fallback,event_key,active_env,api_base_url,dev_server_url,event_api_base_url" {
		t.Errorf("configKeyNames = %s", got)
	}
}

func TestConfigShow_DefaultsConfigAndEnv(t *testing.T) {
	configSetup(t, &config.Config{SigningKey: testSigningKey, ActiveEnv: "staging", APIBaseURL: "https://api.example.com"})
	t.Setenv("INNGEST_EVENT_KEY", configTestEventKey)

	got, err := runCmd(t, NewConfigCmd(), "show")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, testSigningKey) || strings.Contains(got, configTestEventKey) {
		t.Errorf("show leaks a secret:\n%s", got)
	}
	entries, order := configShow(t)
	if strings.Join(order, ",") != strings.Join(configKeyNames(), ",") {
		t.Errorf("keys = %v, want every config key in order", order)
	}
	configRequireEntry(t, entries["api_key"], "", sourceDefault)
	configRequireEntry(t, entries["signing_key"], config.Redact(testSigningKey), sourceConfig)
	configRequireEntry(t, entries["signing_key_fallback"], "", sourceDefault)
	configRequireEntry(t, entries["event_key"], config.Redact(configTestEventKey), "env (INNGEST_EVENT_KEY)")
	configRequireEntry(t, entries["active_env"], "staging", sourceConfig)
	configRequireEntry(t, entries["api_base_url"], "https://api.example.com", sourceConfig)
	configRequireEntry(t, entries["dev_server_url"], config.DefaultDevServerURL, sourceDefault)
	configRequireEntry(t, entries["event_api_base_url"], "https://inn.gs", sourceDefault)
}

func TestConfigShow_EnvWinsOverConfig(t *testing.T) {
	configSetup(t, &config.Config{
		APIKey: configTestAPIKey, SigningKey: testSigningKey, SigningKeyFallback: "signkey-test-ffee",
		EventKey: configTestEventKey, EventAPIBaseURL: "https://events.config.example",
	})

	entries, _ := configShow(t)
	configRequireEntry(t, entries["api_key"], config.Redact(configTestAPIKey), sourceConfig)
	configRequireEntry(t, entries["signing_key_fallback"], config.Redact("signkey-test-ffee"), sourceConfig)
	configRequireEntry(t, entries["event_api_base_url"], "https://events.config.example", sourceConfig)

	t.Setenv("INNGEST_SIGNING_KEY", configTestEnvKey)
	t.Setenv("INNGEST_EVENT_API_BASE_URL", "https://events.env.example")
	entries, _ = configShow(t)
	configRequireEntry(t, entries["signing_key"], config.Redact(configTestEnvKey), "env (INNGEST_SIGNING_KEY)")
	configRequireEntry(t, entries["event_api_base_url"], "https://events.env.example", "env (INNGEST_EVENT_API_BASE_URL)")
	configRequireEntry(t, entries["event_key"], config.Redact(configTestEventKey), sourceConfig)
}

func TestConfigGet(t *testing.T) {
	configSetup(t, &config.Config{SigningKey: testSigningKey})

	obj := configGet(t, "signing_key")
	if len(obj) != 3 || obj["key"] != "signing_key" || obj["value"] != config.Redact(testSigningKey) || obj["source"] != sourceConfig {
		t.Errorf("redacted get = %v", obj)
	}
	if obj := configGet(t, "signing_key", "--raw"); obj["value"] != testSigningKey {
		t.Errorf("--raw get = %v", obj)
	}
	if obj := configGet(t, "active_env"); obj["value"] != "production" || obj["source"] != sourceDefault {
		t.Errorf("default get = %v", obj)
	}
	if obj := configGet(t, "event_key"); obj["value"] != "" || obj["source"] != sourceDefault {
		t.Errorf("unset secret get = %v", obj)
	}

	t.Setenv("INNGEST_API_KEY", configTestAPIKey)
	if obj := configGet(t, "api_key"); obj["value"] != config.Redact(configTestAPIKey) || obj["source"] != "env (INNGEST_API_KEY)" {
		t.Errorf("env get = %v", obj)
	}
}

func TestConfigGet_Errors(t *testing.T) {
	configSetup(t, &config.Config{})

	_, err := runCmd(t, NewConfigCmd(), "get", "bogus")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, `unrecognized config key "bogus"`)
	requireErrContains(t, err, "event_api_base_url")

	if _, err := runCmd(t, NewConfigCmd(), "get"); err == nil {
		t.Error("get without a key must fail")
	}
}

func TestConfigSet_PlainValue(t *testing.T) {
	configSetup(t, &config.Config{EventKey: configTestEventKey})

	obj := configSet(t, "active_env", "  staging ")
	if len(obj) != 3 || obj["status"] != "ok" || obj["key"] != "active_env" || obj["value"] != "staging" {
		t.Errorf("set = %v", obj)
	}
	if state.Config.ActiveEnv != "staging" {
		t.Errorf("state.Config = %+v", state.Config)
	}
	if saved := configSaved(t); saved.ActiveEnv != "staging" || saved.EventKey != configTestEventKey {
		t.Errorf("saved = %+v", saved)
	}

	// event_api_base_url has an env var, but it is unset: no warning.
	if obj := configSet(t, "event_api_base_url", "https://events.example.com"); obj["warning"] != nil || obj["value"] != "https://events.example.com" {
		t.Errorf("set = %v", obj)
	}
	if configSaved(t).EventAPIBaseURL != "https://events.example.com" {
		t.Errorf("saved = %+v", configSaved(t))
	}
}

func TestConfigSet_Secrets(t *testing.T) {
	configSetup(t, &config.Config{})

	got, err := runCmd(t, NewConfigCmd(), "set", "signing_key", " "+testSigningKey+" ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, testSigningKey) {
		t.Errorf("set leaks the secret: %s", got)
	}
	if obj := decodeObject(t, got); obj["value"] != config.Redact(testSigningKey) || obj["warning"] != nil {
		t.Errorf("set = %v", obj)
	}

	if obj := configSet(t, "signing_key_fallback", "abcdef0123456789"); obj["value"] != config.Redact("abcdef0123456789") {
		t.Errorf("set = %v", obj)
	}
	if obj := configSet(t, "api_key", configTestAPIKey); obj["value"] != config.Redact(configTestAPIKey) {
		t.Errorf("set = %v", obj)
	}
	saved := configSaved(t)
	if saved.SigningKey != testSigningKey || saved.SigningKeyFallback != "abcdef0123456789" || saved.APIKey != configTestAPIKey {
		t.Errorf("saved = %+v", saved)
	}
}

func TestConfigSet_EnvOverrideWarning(t *testing.T) {
	configSetup(t, &config.Config{})
	t.Setenv("INNGEST_EVENT_KEY", "evt-env-key-22")

	obj := configSet(t, "event_key", configTestEventKey)
	if obj["warning"] != "INNGEST_EVENT_KEY is set and overrides this value" || obj["value"] != config.Redact(configTestEventKey) {
		t.Errorf("set = %v", obj)
	}
	if configSaved(t).EventKey != configTestEventKey {
		t.Errorf("the value must still be saved: %+v", configSaved(t))
	}
}

func TestConfigSet_Errors(t *testing.T) {
	configSetup(t, &config.Config{SigningKey: testSigningKey})

	for _, args := range [][]string{
		{"set", "bogus", "x"},
		{"set", "signing_key", "bad-key"},
		{"set", "signing_key_fallback", "signkey-test-abc"},
		{"set", "signing_key", " "},
	} {
		_, err := runCmd(t, NewConfigCmd(), args...)
		requireExit(t, err, clierr.ExitUsage)
	}
	_, err := runCmd(t, NewConfigCmd(), "set", "signing_key_fallback", "nothex!!")
	requireErrContains(t, err, "invalid signing key format")
	if state.Config.SigningKey != testSigningKey || state.Config.SigningKeyFallback != "" {
		t.Errorf("rejected values must not be applied: %+v", state.Config)
	}

	if _, err := runCmd(t, NewConfigCmd(), "set", "active_env"); err == nil {
		t.Error("set without a value must fail")
	}

	dir := t.TempDir()
	writeFile(t, dir+"/file", "")
	t.Setenv("INNGEST_CLI_CONFIG", dir+"/file/cli.json")
	config.ResetForTest()
	_, err = runCmd(t, NewConfigCmd(), "set", "active_env", "staging")
	requireErrContains(t, err, "saving config")
}

func TestConfigPath(t *testing.T) {
	configSetup(t, &config.Config{})
	want := t.TempDir() + "/custom.json"
	t.Setenv("INNGEST_CLI_CONFIG", want)
	config.ResetForTest()

	got, err := runCmd(t, NewConfigCmd(), "path")
	if err != nil {
		t.Fatal(err)
	}
	if obj := decodeObject(t, got); len(obj) != 1 || obj["path"] != want {
		t.Errorf("path = %v, want %q", obj, want)
	}

	t.Setenv("INNGEST_CLI_CONFIG", "")
	config.ResetForTest()
	got, err = runCmd(t, NewConfigCmd(), "path")
	if err != nil || decodeObject(t, got)["path"] != config.DefaultConfigPath() {
		t.Errorf("default path = %s (%v), want %s", got, err, config.DefaultConfigPath())
	}

	t.Setenv("INNGEST_CLI_CONFIG", "relative/cli.json")
	config.ResetForTest()
	_, err = runCmd(t, NewConfigCmd(), "path")
	requireErrContains(t, err, "INNGEST_CLI_CONFIG")
}
