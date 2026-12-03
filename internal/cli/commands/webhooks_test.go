package commands

import (
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
)

func TestWebhooksList_InvalidLimit(t *testing.T) {
	srv, rec := newMockServer(t, nil)
	setupCloudState(t, srv.URL)

	_, err := runCmd(t, NewWebhooksCmd(), "list", "--limit", "500")
	requireExit(t, err, clierr.ExitUsage)
	requireErrContains(t, err, "--limit must be between 1 and 100")
	if n := len(rec.all()); n != 0 {
		t.Errorf("invalid limits must not send a request, got %d", n)
	}
}
