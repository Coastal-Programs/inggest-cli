package inngest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBearerToken(t *testing.T) {
	hexKey := "signkey-prod-abcdef0123456789"
	hashed, err := HashSigningKey(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		key  string
		want string
	}{
		{"api key sent raw", testAPIKey, testAPIKey},
		{"hex signing key hashed", hexKey, hashed},
		{"non-hex signing key falls back to raw", "signkey-test-nothex!", "signkey-test-nothex!"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bearerToken(tt.key); got != tt.want {
				t.Errorf("bearerToken() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGuardPlaintextAuth(t *testing.T) {
	tests := []struct {
		url    string
		wantOK bool
	}{
		{"https://api.inngest.com/v2/runs", true},
		{"http://localhost:8288/v0/gql", true},
		{"http://app.localhost/x", true},
		{"http://127.0.0.1:8288/x", true},
		{"http://[::1]:8288/x", true},
		{"http://api.example.com/v2/runs", false},
		{"http://10.0.0.5/x", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, tt.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = guardPlaintextAuth(req)
			if tt.wantOK && err != nil {
				t.Errorf("guardPlaintextAuth = %v, want nil", err)
			}
			if !tt.wantOK && !errors.Is(err, ErrPlaintextCredentials) {
				t.Errorf("guardPlaintextAuth = %v, want ErrPlaintextCredentials", err)
			}
		})
	}
}

func TestDo_RefusesCredentialOverPlaintext(t *testing.T) {
	c := NewClient(ClientOptions{SigningKey: testAPIKey, APIBaseURL: "http://api.example.com"})
	_, err := c.v2Get(context.Background(), "runs", nil, nil)
	if !errors.Is(err, ErrPlaintextCredentials) {
		t.Fatalf("err = %v, want ErrPlaintextCredentials", err)
	}

	// Without a credential the request may proceed (it fails on DNS, not the guard).
	anon := NewClient(ClientOptions{APIBaseURL: "http://api.invalid", Timeout: time.Second})
	if _, err := anon.v2Get(context.Background(), "runs", nil, nil); errors.Is(err, ErrPlaintextCredentials) {
		t.Error("guard must not trigger when no credential is attached")
	}
}

func TestDoWithRetry_CancelledDuringBackoff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	start := time.Now()
	_, err := newCloudClient(srv).v2Get(ctx, "runs", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "cancelled while retrying") {
		t.Fatalf("err = %v, want cancellation during backoff", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("backoff ignored cancellation: took %s", elapsed)
	}
}

// TestDoWithRetry_RetryAfterBeyondDeadline proves a Retry-After longer than
// the remaining deadline fails fast as rate limited instead of sleeping.
func TestDoWithRetry_RetryAfterBeyondDeadline(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := newCloudClient(srv).v2Get(ctx, "runs", nil, nil)
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.Code != "rate_limited" {
		t.Fatalf("err = %v, want 429 rate_limited", err)
	}
	if time.Since(start) > time.Second || calls.Load() != 1 {
		t.Errorf("waited %s over %d calls; want an immediate failure", time.Since(start), calls.Load())
	}
}

func TestDoWithRetry_NotImplemented(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusNotImplemented)
	}))
	t.Cleanup(srv.Close)

	_, err := newCloudClient(srv).v2Get(t.Context(), "account/usage", nil, nil)
	if apiErr, ok := AsAPIError(err); !ok || apiErr.StatusCode != http.StatusNotImplemented {
		t.Fatalf("err = %v, want 501 Not Implemented", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("server received %d requests, want 1", got)
	}
}

// TestDoWithRetry_ServerErrorBeyondDeadline returns the 5xx for decoding when
// there is no time left to retry.
func TestDoWithRetry_ServerErrorBeyondDeadline(t *testing.T) {
	withBackoff(t, 10*time.Second)
	srv := newErrorServer(t, http.StatusBadGateway, testServerErrorResp)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := newCloudClient(srv).v2Get(ctx, "runs", nil, nil)
	if apiErr, ok := AsAPIError(err); !ok || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("err = %v, want the 502 decoded", err)
	}
}

func TestDoWithRetry_RetriesGetServerErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			writeJSON(w, http.StatusServiceUnavailable, testServerErrorResp)
			return
		}
		writeJSON(w, http.StatusOK, testEmptyListResp)
	}))
	defer srv.Close()
	if _, err := newCloudClient(srv).ListApps(context.Background(), false); err != nil || calls.Load() != 3 {
		t.Fatalf("ListApps = %v after %d calls, want success on the third", err, calls.Load())
	}
}

func TestDoWithRetry_GetServerErrorsExhausted(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, http.StatusInternalServerError, testServerErrorResp)
	}))
	defer srv.Close()
	_, err := newCloudClient(srv).ListApps(context.Background(), false)
	if apiErr, ok := AsAPIError(err); !ok || apiErr.StatusCode != http.StatusInternalServerError || calls.Load() != maxRetries {
		t.Fatalf("err = %v after %d calls", err, calls.Load())
	}
}

func TestDoWithRetry_PostServerErrorNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, http.StatusInternalServerError, testServerErrorResp)
	}))
	defer srv.Close()
	if _, err := newCloudClient(srv).CancelRun(context.Background(), testRunID1); err == nil || calls.Load() != 1 {
		t.Fatalf("err = %v after %d calls, want one attempt", err, calls.Load())
	}
}

func TestDoWithRetry_GetNetworkErrorsRetried(t *testing.T) {
	var calls atomic.Int32
	failing := &countingTransport{calls: &calls, err: errors.New("connection reset")}
	c := NewClient(ClientOptions{APIBaseURL: "https://api.example.test", SigningKey: testAPIKey})
	c.httpClient.Transport = failing
	if _, err := c.ListApps(context.Background(), false); err == nil || calls.Load() != maxRetries {
		t.Fatalf("GET err = %v after %d calls, want %d attempts", err, calls.Load(), maxRetries)
	}

	calls.Store(0)
	if _, err := c.CancelRun(context.Background(), testRunID1); err == nil || calls.Load() != 1 {
		t.Fatalf("POST err = %v after %d calls, want one attempt", err, calls.Load())
	}
}

func TestDoWithRetry_NetworkRetryCancelled(t *testing.T) {
	withBackoff(t, 10*time.Second)
	var calls atomic.Int32
	c := NewClient(ClientOptions{APIBaseURL: "https://api.example.test", SigningKey: testAPIKey})
	c.httpClient.Transport = &countingTransport{calls: &calls, err: errors.New("connection reset")}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := c.ListApps(ctx, false)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancellation", err)
	}
}

// countingTransport fails every request with err and counts attempts.
type countingTransport struct {
	calls *atomic.Int32
	err   error
}

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, c.err
}

func TestRetryWait(t *testing.T) {
	tests := []struct {
		header string
		want   time.Duration
	}{
		{"", retryBackoff(1)},
		{"2", 2 * time.Second},
		{"3600", maxRetryAfter},
		{"-5", 0},
		{"soon", retryBackoff(1)},
		{time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), 0},
		{time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), maxRetryAfter},
	}
	for _, tt := range tests {
		if got := retryWait(tt.header, 1); got != tt.want {
			t.Errorf("retryWait(%q) = %s, want %s", tt.header, got, tt.want)
		}
	}
}

func TestRetryBackoffDefault(t *testing.T) {
	if defaultRetryBackoff(0) != time.Second || defaultRetryBackoff(1) != 2*time.Second {
		t.Errorf("default backoff = %s, %s", defaultRetryBackoff(0), defaultRetryBackoff(1))
	}
}

func TestDevModeNeverSendsCredentials(t *testing.T) {
	srv := newDevServer(t, map[string]v2Route{"GET /api/v2/envs": staticRoute(testEmptyListResp)})
	c := NewClient(ClientOptions{DevServerURL: srv.URL, DevMode: true, SigningKey: testSigningKey, SigningKeyFallback: testSigningKey})
	if _, err := c.ListEnvironments(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDevModeRouteNotFoundHint(t *testing.T) {
	srv := newErrorServer(t, http.StatusNotFound, "404 page not found")
	_, err := newDevClient(srv).ListRuns(context.Background(), ListRunsOptions{})
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.Code != "dev_server_outdated" || !strings.Contains(apiErr.Message, "npx inngest-cli@latest dev") ||
		!strings.Contains(apiErr.Message, "/api/v2/runs") {
		t.Fatalf("err = %v, want an upgrade hint", err)
	}

	// A resource 404 (with an error code) is left alone.
	resource := newErrorServer(t, http.StatusNotFound, testNotFoundResp)
	_, err = newDevClient(resource).GetRun(context.Background(), testRunID1)
	if apiErr, ok := AsAPIError(err); !ok || apiErr.Code != "not_found" {
		t.Fatalf("err = %v, want not_found untouched", err)
	}

	// Cloud 404s never get the hint.
	cloud := newErrorServer(t, http.StatusNotFound, "404 page not found")
	_, err = newCloudClient(cloud).ListRuns(context.Background(), ListRunsOptions{})
	if apiErr, ok := AsAPIError(err); !ok || apiErr.Code != "" {
		t.Fatalf("err = %v, want no hint in cloud mode", err)
	}
}

func TestNewClient_Timeout(t *testing.T) {
	if got := NewClient(ClientOptions{}).httpClient.Timeout; got != 30*time.Second {
		t.Errorf("default timeout = %s, want 30s", got)
	}
	if got := NewClient(ClientOptions{Timeout: 5 * time.Second}).httpClient.Timeout; got != 5*time.Second {
		t.Errorf("custom timeout = %s, want 5s", got)
	}
	if got := NewClient(ClientOptions{Timeout: -1}).httpClient.Timeout; got != 30*time.Second {
		t.Errorf("negative timeout = %s, want default", got)
	}
}

func TestEventURL_DevFallbackKey(t *testing.T) {
	c := NewClient(ClientOptions{DevMode: true, DevServerURL: "http://localhost:8288"})
	if got := c.eventURL(); got != "http://localhost:8288/e/test" {
		t.Errorf("eventURL() = %s, want placeholder key in dev mode", got)
	}
}
