package clierr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"

	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

func TestExitCodeAndCode(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	bg := context.Background()

	tests := []struct {
		name     string
		ctx      context.Context
		err      error
		wantExit int
		wantCode string
	}{
		{"nil", bg, nil, ExitOK, ""},
		{"generic", bg, errors.New("boom"), ExitError, CodeError},
		{"nil ctx", nil, errors.New("boom"), ExitError, CodeError},
		{"interrupted ctx", cancelled, errors.New("x"), ExitInterrupted, CodeInterrupted},
		{"context.Canceled", bg, fmt.Errorf("wrapped: %w", context.Canceled), ExitInterrupted, CodeInterrupted},
		{"usage", bg, Usagef("bad %s", "flag"), ExitUsage, CodeUsage},
		{"wrapped usage", bg, fmt.Errorf("ctx: %w", Usage(errors.New("bad"))), ExitUsage, CodeUsage},
		{"conflict", bg, Conflict(errors.New("dup")), ExitConflict, CodeConflict},
		{"check failed", bg, CheckFailedf("run %s failed", "r1"), ExitCheckFailed, CodeCheckFailed},
		{"signing key required", bg, fmt.Errorf("listing jobs: %w", inngest.ErrV1NeedsSigningKey), ExitAuth, "signing_key_required"},
		{"event key required", bg, fmt.Errorf("sending events: %w", inngest.ErrBatchNeedsEventKey), ExitAuth, "event_key_required"},
		{"insecure URL", bg, fmt.Errorf("listing apps: %w", inngest.ErrPlaintextCredentials), ExitUsage, "insecure_url"},
		{"401", bg, &inngest.APIError{StatusCode: http.StatusUnauthorized}, ExitAuth, CodeAuth},
		{"403 with code", bg, &inngest.APIError{StatusCode: http.StatusForbidden, Code: "insufficient_scope"}, ExitAuth, "insufficient_scope"},
		{"404", bg, fmt.Errorf("get: %w", &inngest.APIError{StatusCode: http.StatusNotFound}), ExitNotFound, CodeNotFound},
		{"409", bg, &inngest.APIError{StatusCode: http.StatusConflict, Code: "run_already_cancelled"}, ExitConflict, "run_already_cancelled"},
		{"429", bg, &inngest.APIError{StatusCode: http.StatusTooManyRequests}, ExitRateLimited, CodeRateLimited},
		{"500", bg, &inngest.APIError{StatusCode: http.StatusInternalServerError, Code: "internal_error"}, ExitError, "internal_error"},
		{"deadline", bg, fmt.Errorf("req: %w", context.DeadlineExceeded), ExitNetwork, CodeNetwork},
		{"url error", bg, &url.Error{Op: "Get", URL: "http://x", Err: errors.New("refused")}, ExitNetwork, CodeNetwork},
		{"net error", bg, &net.OpError{Op: "dial", Err: errors.New("refused")}, ExitNetwork, CodeNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExitCode(tt.ctx, tt.err); got != tt.wantExit {
				t.Errorf("ExitCode = %d, want %d", got, tt.wantExit)
			}
			if got := Code(tt.ctx, tt.err); got != tt.wantCode {
				t.Errorf("Code = %q, want %q", got, tt.wantCode)
			}
		})
	}
}

func TestWrappersPassNilThrough(t *testing.T) {
	if Usage(nil) != nil || Conflict(nil) != nil || CheckFailed(nil) != nil {
		t.Fatal("wrapping nil must return nil")
	}
}

func TestErrorUnwrapAndMessage(t *testing.T) {
	inner := errors.New("inner")
	err := Usage(inner)
	if err.Error() != "inner" {
		t.Errorf("Error() = %q", err.Error())
	}
	if !errors.Is(err, inner) {
		t.Error("Usage must unwrap to the inner error")
	}
}

func TestHTTPStatus(t *testing.T) {
	if got := HTTPStatus(fmt.Errorf("x: %w", &inngest.APIError{StatusCode: 409})); got != 409 {
		t.Errorf("HTTPStatus = %d, want 409", got)
	}
	if got := HTTPStatus(errors.New("plain")); got != 0 {
		t.Errorf("HTTPStatus = %d, want 0", got)
	}
}
