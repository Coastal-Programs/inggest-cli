package inngest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrPlaintextCredentials is returned when a request would send a credential
// over plaintext HTTP to a non-loopback host.
var ErrPlaintextCredentials = errors.New("inngest: refusing to send credentials over plaintext HTTP to a non-local host (use https://)")

// ErrV1NeedsSigningKey is returned when a v1 endpoint is called without a
// signing key: API keys only work with the v2 API.
var ErrV1NeedsSigningKey = errors.New("inngest: this command uses the REST v1 API, which needs a signing key " +
	"(set INNGEST_SIGNING_KEY or run: inngest auth login --signing-key ...); API keys only work with the v2 API")

var signingKeyPrefixRegexp = regexp.MustCompile(`^signkey-\w+-`)

const (
	defaultAPIBaseURL   = "https://api.inngest.com"
	defaultDevServerURL = "http://localhost:8288"
	defaultEventHost    = "https://inn.gs"
	maxRetries          = 3
	maxRetryAfter       = 30 * time.Second

	// headerEventIDSeed makes Event API sends idempotent across retries; the
	// value format matches the official SDKs.
	headerEventIDSeed = "X-Inngest-Event-Id-Seed"
)

// retryBackoff is the wait before retry attempt+1 when the server gives no
// Retry-After. A variable so tests can shorten it.
var retryBackoff = func(attempt int) time.Duration {
	return time.Duration(attempt+1) * time.Second
}

// Client is the Inngest API client.
type Client struct {
	signingKey         string
	signingKeyFallback string
	v1SigningKey       string
	eventKey           string
	env                string
	apiBaseURL         string
	devServerURL       string
	eventBaseURL       string
	devMode            bool
	httpClient         *http.Client
	userAgent          string
}

// ClientOptions configures a new Client.
type ClientOptions struct {
	// SigningKey is the REST credential: an API key or a signing key.
	SigningKey         string
	SigningKeyFallback string
	// V1SigningKey is the signing key for v1 endpoints. When empty, SigningKey
	// is used if it is a signing key.
	V1SigningKey    string
	EventKey        string
	EventAPIBaseURL string // default: https://inn.gs
	Env             string
	APIBaseURL      string // default: https://api.inngest.com
	DevServerURL    string // default: http://localhost:8288
	DevMode         bool
	UserAgent       string
	Timeout         time.Duration // per-request timeout; default 30s
}

// NewClient creates a new Inngest API client.
func NewClient(opts ClientOptions) *Client {
	ua := opts.UserAgent
	if ua == "" {
		ua = "inngest-cli/dev"
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	}

	return &Client{
		signingKey:         opts.SigningKey,
		signingKeyFallback: opts.SigningKeyFallback,
		v1SigningKey:       opts.V1SigningKey,
		eventKey:           opts.EventKey,
		env:                opts.Env,
		apiBaseURL:         baseURL(opts.APIBaseURL, defaultAPIBaseURL),
		devServerURL:       baseURL(opts.DevServerURL, defaultDevServerURL),
		eventBaseURL:       baseURL(opts.EventAPIBaseURL, defaultEventHost),
		devMode:            opts.DevMode,
		userAgent:          ua,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}
}

func baseURL(value, fallback string) string {
	if value == "" {
		value = fallback
	}
	return strings.TrimRight(value, "/")
}

// IsDevMode reports whether the client targets the local dev server.
func (c *Client) IsDevMode() bool { return c.devMode }

// HasEventKey reports whether an event key is configured.
func (c *Client) HasEventKey() bool { return c.eventKey != "" }

// retryPolicy says which failures a request may be retried on.
type retryPolicy int

const (
	// retryRateLimited retries only 429s: the server did not process the request.
	retryRateLimited retryPolicy = iota
	// retryTransient also retries 5xx (except 501) and network errors on idempotent requests.
	retryTransient
)

func policyFor(method string) retryPolicy {
	if method == http.MethodGet || method == http.MethodHead {
		return retryTransient
	}
	return retryRateLimited
}

func (p retryPolicy) retriesServerError(status int) bool {
	return p == retryTransient && status >= http.StatusInternalServerError && status != http.StatusNotImplemented
}

// do sends an API request authenticated with the REST credential.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	return c.doAuth(req, c.signingKey)
}

// doAuth sends req with credential as a Bearer token (never in dev mode),
// retrying per the method's policy and falling back to the secondary signing
// key on 401.
func (c *Client) doAuth(req *http.Request, credential string) (*http.Response, error) {
	if c.devMode {
		credential = ""
	}
	bodyBytes, err := bufferBody(req)
	if err != nil {
		return nil, err
	}
	c.setCommonHeaders(req)
	if credential != "" {
		if err := guardPlaintextAuth(req); err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+bearerToken(credential))
	}

	policy := policyFor(req.Method)
	resp, err := c.doWithRetry(req, bodyBytes, policy)
	if err != nil {
		return nil, err
	}

	// If auth failed and we have a fallback key, retry with it.
	if resp.StatusCode == http.StatusUnauthorized && credential != "" &&
		c.signingKeyFallback != "" && c.signingKeyFallback != credential {
		_ = resp.Body.Close()
		req.Header.Set("Authorization", "Bearer "+bearerToken(c.signingKeyFallback))
		return c.doWithRetry(req, bodyBytes, policy)
	}

	return resp, nil
}

// doProbe sends a dev-server probe without credentials. Network errors are not
// retried: an offline dev server should be reported straight away.
func (c *Client) doProbe(req *http.Request) (*http.Response, error) {
	c.setCommonHeaders(req)
	return c.doWithRetry(req, nil, retryRateLimited)
}

// doEvent sends an Event API request. The event key travels in the URL path,
// so no Authorization header is attached. Seeded sends are deduplicated by the
// server and may be retried on 5xx and network errors.
func (c *Client) doEvent(req *http.Request) (*http.Response, error) {
	if !c.devMode {
		if err := guardPlaintextAuth(req); err != nil {
			return nil, err
		}
	}
	bodyBytes, err := bufferBody(req)
	if err != nil {
		return nil, err
	}
	c.setCommonHeaders(req)
	policy := retryRateLimited
	if req.Header.Get(headerEventIDSeed) != "" {
		policy = retryTransient
	}
	return c.doWithRetry(req, bodyBytes, policy)
}

func (c *Client) setCommonHeaders(req *http.Request) {
	req.Header.Set("User-Agent", c.userAgent)
	if c.env != "" && !c.devMode {
		req.Header.Set("X-Inngest-Env", c.env)
	}
}

// bufferBody reads the request body so it can be replayed on retries.
func bufferBody(req *http.Request) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, fmt.Errorf("reading request body: %w", err)
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(b))
	return b, nil
}

// bearerToken returns the credential to send: signing keys are hashed per the
// SDK convention so the raw key never leaves the machine; API keys (no
// "signkey-" prefix) are sent as-is.
func bearerToken(key string) string {
	if !signingKeyPrefixRegexp.MatchString(key) {
		return key
	}
	hashed, err := HashSigningKey(key)
	if err != nil {
		// Non-hex self-hosted key: the server accepts the raw form too.
		return key
	}
	return hashed
}

// IsSigningKey reports whether key looks like a signing key: "signkey-…" or a
// raw hex key (self-hosted). API keys are neither.
func IsSigningKey(key string) bool {
	if signingKeyPrefixRegexp.MatchString(key) {
		return true
	}
	if key == "" || len(key)%2 != 0 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

// v1Credential returns the signing key for v1 endpoints.
func (c *Client) v1Credential() (string, error) {
	if c.devMode {
		return "", nil
	}
	key := c.v1SigningKey
	if key == "" {
		key = c.signingKey
	}
	if !IsSigningKey(key) {
		return "", ErrV1NeedsSigningKey
	}
	return key, nil
}

// guardPlaintextAuth refuses to send credentials in an http:// request unless
// the host is loopback (the local dev server). Mirrors the official Inngest CLI.
func guardPlaintextAuth(req *http.Request) error {
	if req.URL.Scheme != "http" {
		return nil
	}
	host := req.URL.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return ErrPlaintextCredentials
}

// doWithRetry executes req, retrying 429s always and transient failures when
// policy allows. bodyBytes resets the body before each attempt.
func (c *Client) doWithRetry(req *http.Request, bodyBytes []byte, policy retryPolicy) (*http.Response, error) {
	ctx := req.Context()
	for attempt := 0; ; attempt++ {
		if bodyBytes != nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}
		last := attempt == maxRetries-1

		resp, err := c.httpClient.Do(req) //nolint:gosec // URL constructed from configured API base, not untrusted input
		if err != nil {
			if policy != retryTransient || last || ctx.Err() != nil {
				return nil, fmt.Errorf("request failed: %w", err)
			}
			if err := sleepCtx(ctx, retryBackoff(attempt)); err != nil {
				return nil, err
			}
			continue
		}

		rateLimited := resp.StatusCode == http.StatusTooManyRequests
		serverError := policy.retriesServerError(resp.StatusCode)
		if !rateLimited && !serverError {
			return resp, nil
		}

		wait := retryWait(resp.Header.Get("Retry-After"), attempt)
		if last || exceedsDeadline(ctx, wait) {
			if rateLimited {
				_ = resp.Body.Close()
				return nil, &APIError{
					StatusCode: http.StatusTooManyRequests,
					Code:       "rate_limited",
					Message:    "rate limited by the Inngest API; try again later",
				}
			}
			return resp, nil // let the caller decode the 5xx error body
		}
		_ = resp.Body.Close()
		if err := sleepCtx(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// retryWait honours Retry-After (seconds or HTTP date), capped at maxRetryAfter.
func retryWait(retryAfter string, attempt int) time.Duration {
	wait := retryBackoff(attempt)
	if retryAfter != "" {
		if seconds, err := strconv.Atoi(retryAfter); err == nil {
			wait = time.Duration(seconds) * time.Second
		} else if t, err := http.ParseTime(retryAfter); err == nil {
			wait = time.Until(t)
		}
	}
	return min(max(wait, 0), maxRetryAfter)
}

func exceedsDeadline(ctx context.Context, wait time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return ok && time.Until(deadline) < wait
}

// sleepCtx waits for d unless ctx is cancelled first (Ctrl+C, --timeout).
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("request cancelled while retrying: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// restURL returns the REST v1 API URL for the given path.
func (c *Client) restURL(path string) string {
	base := c.apiBaseURL
	if c.devMode {
		base = c.devServerURL
	}
	return base + "/v1/" + strings.TrimLeft(path, "/")
}

// eventURL returns the event ingestion URL. The dev server accepts any event
// key, so it always gets a placeholder: a real key must not leave in dev mode.
func (c *Client) eventURL() string {
	if c.devMode {
		return c.devServerURL + "/e/test"
	}
	return c.eventBaseURL + "/e/" + c.eventKey
}

// devURL returns a dev server URL for the given path.
func (c *Client) devURL(path string) string {
	return c.devServerURL + "/" + strings.TrimLeft(path, "/")
}

// HashSigningKey hashes a signing key to match the Inngest SDK convention.
// The raw key is never sent over the wire — instead:
//  1. Strip the "signkey-{env}-" prefix
//  2. Hex-decode the remaining string
//  3. SHA-256 hash those bytes
//  4. Hex-encode the hash
//
// This matches inngest/inngest pkg/authn/signing_key_strategy.go HashedSigningKey
// and inngest/inngest-js helpers/strings.ts hashSigningKey.
func HashSigningKey(key string) (string, error) {
	normalized := signingKeyPrefixRegexp.ReplaceAllString(key, "")
	raw, err := hex.DecodeString(normalized)
	if err != nil {
		return "", fmt.Errorf("signing key is not valid hex: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
