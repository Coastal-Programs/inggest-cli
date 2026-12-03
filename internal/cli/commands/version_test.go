package commands

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/state"
)

const testVersion = "v1.2.3"

func TestVersionCmdOutput(t *testing.T) {
	state.AppVersion = testVersion
	state.Output = "json"

	cmd := NewVersionCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	got := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	var result map[string]string
	if err := json.Unmarshal([]byte(got), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v\nraw output: %s", err, got)
	}

	if v, ok := result["version"]; !ok || v != testVersion {
		t.Errorf("expected version %q, got %q", testVersion, v)
	}
	if v, ok := result["os"]; !ok || v != runtime.GOOS {
		t.Errorf("expected os %q, got %q", runtime.GOOS, v)
	}
	if v, ok := result["arch"]; !ok || v != runtime.GOARCH {
		t.Errorf("expected arch %q, got %q", runtime.GOARCH, v)
	}
}

func TestVersionCmdTextOutput(t *testing.T) {
	state.AppVersion = testVersion
	state.Output = "text"

	cmd := NewVersionCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	got := captureStdout(t, func() {
		if err := cmd.Execute(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if !strings.Contains(got, testVersion) {
		t.Errorf("expected output to contain %q, got: %s", testVersion, got)
	}
}
