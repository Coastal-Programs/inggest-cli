// Package clierr maps CLI failures onto stable exit codes and machine-readable
// error codes so scripts and agents can branch on them.
package clierr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"

	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

// Exit codes. They are part of the CLI's public contract; never renumber them.
const (
	ExitOK          = 0
	ExitError       = 1
	ExitInterrupted = 2 // Ctrl+C / SIGTERM
	ExitUsage       = 3 // bad flags, arguments or input
	ExitAuth        = 4 // required credential missing or rejected (401/403)
	ExitNotFound    = 5 // 404
	ExitConflict    = 6 // 409, e.g. run already cancelled
	ExitRateLimited = 7 // 429 after retries
	ExitNetwork     = 8 // connection failure or timeout
	ExitCheckFailed = 9 // a health/status check failed, or a waited-on run did not complete
)

// Machine-readable codes used when an error carries no API error code.
const (
	CodeError       = "error"
	CodeInterrupted = "interrupted"
	CodeUsage       = "usage"
	CodeAuth        = "unauthorized"
	CodeNotFound    = "not_found"
	CodeConflict    = "conflict"
	CodeRateLimited = "rate_limited"
	CodeNetwork     = "network_error"
	CodeCheckFailed = "check_failed"
)

// Error attaches an explicit exit code to an underlying error.
type Error struct {
	Exit int
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func wrap(exit int, code string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Exit: exit, Code: code, Err: err}
}

// Usage marks err as a usage error (exit 3).
func Usage(err error) error { return wrap(ExitUsage, CodeUsage, err) }

// Usagef builds a usage error from a format string.
func Usagef(format string, args ...any) error {
	return Usage(fmt.Errorf(format, args...))
}

// Conflict marks err as a conflict (exit 6).
func Conflict(err error) error { return wrap(ExitConflict, CodeConflict, err) }

// CheckFailed marks err as a failed check (exit 9).
func CheckFailed(err error) error { return wrap(ExitCheckFailed, CodeCheckFailed, err) }

// CheckFailedf builds a failed-check error from a format string.
func CheckFailedf(format string, args ...any) error {
	return CheckFailed(fmt.Errorf(format, args...))
}

// ExitCode returns the process exit code for err. ctx is the command context:
// once it is cancelled every failure counts as an interruption.
func ExitCode(ctx context.Context, err error) int {
	code, _ := classify(ctx, err)
	return code
}

// Code returns the machine-readable error code for err: the API's own code when
// there is one, otherwise a CLI error code.
func Code(ctx context.Context, err error) string {
	_, code := classify(ctx, err)
	return code
}

// HTTPStatus returns the HTTP status behind err, or 0 when there is none.
func HTTPStatus(err error) int {
	if apiErr, ok := errors.AsType[*inngest.APIError](err); ok {
		return apiErr.StatusCode
	}
	return 0
}

func classify(ctx context.Context, err error) (int, string) {
	if err == nil {
		return ExitOK, ""
	}
	if (ctx != nil && ctx.Err() == context.Canceled) || errors.Is(err, context.Canceled) {
		return ExitInterrupted, CodeInterrupted
	}
	if cliErr, ok := errors.AsType[*Error](err); ok {
		return cliErr.Exit, cliErr.Code
	}
	switch {
	case errors.Is(err, inngest.ErrV1NeedsSigningKey):
		return ExitAuth, "signing_key_required"
	case errors.Is(err, inngest.ErrBatchNeedsEventKey):
		return ExitAuth, "event_key_required"
	case errors.Is(err, inngest.ErrPlaintextCredentials):
		return ExitUsage, "insecure_url"
	}
	if apiErr, ok := errors.AsType[*inngest.APIError](err); ok {
		return classifyAPI(apiErr)
	}
	if isNetworkError(err) {
		return ExitNetwork, CodeNetwork
	}
	return ExitError, CodeError
}

func classifyAPI(apiErr *inngest.APIError) (int, string) {
	exit, code := ExitError, CodeError
	switch apiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		exit, code = ExitAuth, CodeAuth
	case http.StatusNotFound:
		exit, code = ExitNotFound, CodeNotFound
	case http.StatusConflict:
		exit, code = ExitConflict, CodeConflict
	case http.StatusTooManyRequests:
		exit, code = ExitRateLimited, CodeRateLimited
	}
	if apiErr.Code != "" {
		code = apiErr.Code
	}
	return exit, code
}

func isNetworkError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}
