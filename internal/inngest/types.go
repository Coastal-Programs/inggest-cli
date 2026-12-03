package inngest

import (
	"encoding/json"
	"time"
)

// Shapes follow the Inngest REST API v2 (https://api-docs.inngest.com/api-specs/v2.json
// and proto/api/v2/service.proto). Output keys are camelCase throughout. The
// Cloud handlers are closed source, so decoding is lenient: missing fields
// decode to zero values and 64-bit integers accept numbers or strings.

// Function represents an Inngest function.
type Function struct {
	ID             string                  `json:"id"`
	Name           string                  `json:"name"`
	Slug           string                  `json:"slug"`
	IsPaused       bool                    `json:"isPaused"`
	IsArchived     bool                    `json:"isArchived"`
	Triggers       []FunctionTrigger       `json:"triggers,omitempty"`
	FailureHandler *FunctionFailureHandler `json:"failureHandler,omitempty"`
	Configuration  *FunctionConfiguration  `json:"configuration,omitempty"`
	App            *App                    `json:"app,omitempty"`
}

// FunctionTrigger defines what triggers a function: type is EVENT or CRON.
type FunctionTrigger struct {
	Type      string `json:"type"`
	Value     string `json:"value"`
	Condition string `json:"if,omitempty"`
}

// FunctionFailureHandler is the function that runs when this one fails.
type FunctionFailureHandler struct {
	Slug string `json:"slug"`
	Name string `json:"name,omitempty"`
}

// FunctionConfiguration holds the parsed configuration for a function.
type FunctionConfiguration struct {
	Cancellations []CancellationConfig `json:"cancellations,omitempty"`
	Retries       *RetryConfig         `json:"retries,omitempty"`
	Priority      string               `json:"priority,omitempty"`
	EventsBatch   *EventsBatchConfig   `json:"eventsBatch,omitempty"`
	Concurrency   []ConcurrencyConfig  `json:"concurrency,omitempty"`
	RateLimit     *RateLimitConfig     `json:"rateLimit,omitempty"`
	Debounce      *DebounceConfig      `json:"debounce,omitempty"`
	Throttle      *ThrottleConfig      `json:"throttle,omitempty"`
	Singleton     *SingletonConfig     `json:"singleton,omitempty"`
}

// CancellationConfig is an event that cancels the function's runs.
type CancellationConfig struct {
	Event     string `json:"event"`
	Timeout   string `json:"timeout,omitempty"`
	Condition string `json:"condition,omitempty"`
}

// RetryConfig defines retry behaviour for a function.
type RetryConfig struct {
	Value     int  `json:"value"`
	IsDefault bool `json:"isDefault"`
}

// ConcurrencyLimit wraps a concurrency limit value.
type ConcurrencyLimit struct {
	Value       int  `json:"value"`
	IsPlanLimit bool `json:"isPlanLimit,omitempty"`
}

// ConcurrencyConfig defines concurrency limits for a function.
type ConcurrencyConfig struct {
	Scope string            `json:"scope"`
	Limit *ConcurrencyLimit `json:"limit,omitempty"`
	Key   string            `json:"key,omitempty"`
}

// RateLimitConfig defines rate limiting for a function.
type RateLimitConfig struct {
	Limit  int    `json:"limit"`
	Period string `json:"period"`
	Key    string `json:"key,omitempty"`
}

// DebounceConfig defines debounce settings for a function.
type DebounceConfig struct {
	Period string `json:"period"`
	Key    string `json:"key,omitempty"`
}

// ThrottleConfig defines throttle settings for a function.
type ThrottleConfig struct {
	Burst  int    `json:"burst"`
	Limit  int    `json:"limit"`
	Period string `json:"period"`
	Key    string `json:"key,omitempty"`
}

// EventsBatchConfig defines event batching for a function.
type EventsBatchConfig struct {
	MaxSize int    `json:"maxSize"`
	Timeout string `json:"timeout"`
	Key     string `json:"key,omitempty"`
}

// SingletonConfig limits a function to one run at a time: mode is SKIP or CANCEL.
type SingletonConfig struct {
	Mode string `json:"mode"`
	Key  string `json:"key,omitempty"`
}

// App represents an Inngest app (a synced SDK deployment). In the dev server
// the app ID is the app name.
type App struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Method        string     `json:"method,omitempty"` // SERVE, CONNECT, API
	AppVersion    string     `json:"appVersion,omitempty"`
	IsArchived    bool       `json:"isArchived"`
	FunctionCount int        `json:"functionCount"`
	CreatedAt     *time.Time `json:"createdAt,omitempty"`
	ArchivedAt    *time.Time `json:"archivedAt,omitempty"`
	LatestSync    *AppSync   `json:"latestSync,omitempty"`
}

// AppSync describes the most recent sync of an app; SDK details live here.
type AppSync struct {
	Status      string     `json:"status,omitempty"`
	SyncedAt    *time.Time `json:"syncedAt,omitempty"`
	SDKLanguage string     `json:"sdkLanguage,omitempty"`
	SDKVersion  string     `json:"sdkVersion,omitempty"`
	Framework   string     `json:"framework,omitempty"`
	URL         string     `json:"url,omitempty"`
	Error       string     `json:"error,omitempty"`
	AppVersion  string     `json:"appVersion,omitempty"`
}

// SyncError is the code and message of a failed sync.
type SyncError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Sync is one entry of an app's sync history.
type Sync struct {
	ID          string     `json:"id"`
	AppID       string     `json:"appId"`
	Status      string     `json:"status"`
	URL         string     `json:"url,omitempty"`
	SDKLanguage string     `json:"sdkLanguage,omitempty"`
	SDKVersion  string     `json:"sdkVersion,omitempty"`
	Framework   string     `json:"framework,omitempty"`
	AppVersion  string     `json:"appVersion,omitempty"`
	Error       *SyncError `json:"error,omitempty"`
	CreatedAt   *time.Time `json:"createdAt,omitempty"`
}

// Environment represents an Inngest environment: type is PRODUCTION, TEST or BRANCH.
type Environment struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	IsArchived bool       `json:"isArchived"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
}

// UnmarshalJSON fills in PRODUCTION for an empty type: protobuf JSON omits
// the zero enum value.
func (e *Environment) UnmarshalJSON(b []byte) error {
	type plain Environment
	if err := json.Unmarshal(b, (*plain)(e)); err != nil {
		return err
	}
	if e.Type == "" {
		e.Type = "PRODUCTION"
	}
	return nil
}

// Event is a stored event as returned by the v2 events API.
type Event struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	ReceivedAt     *time.Time      `json:"receivedAt,omitempty"`
	OccurredAt     *time.Time      `json:"occurredAt,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
	Version        string          `json:"version,omitempty"`
	Source         *EventSource    `json:"source,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
}

// EventSource identifies where an event came from (e.g. a webhook).
type EventSource struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// EventSchema describes the shape of one event type's data.
type EventSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

// FunctionRef identifies a function and optionally its app.
type FunctionRef struct {
	ID   string  `json:"id"`
	Name string  `json:"name,omitempty"`
	Slug string  `json:"slug,omitempty"`
	App  *AppRef `json:"app,omitempty"`
}

type AppRef struct {
	ID string `json:"id"`
}

// RunDeferredFrom is the function that deferred a run.
type RunDeferredFrom struct {
	FunctionSlug string `json:"functionSlug"`
	FunctionName string `json:"functionName,omitempty"`
}

// FunctionRun represents a function execution. Status is one of QUEUED,
// RUNNING, COMPLETED, FAILED, CANCELLED, SKIPPED, PAUSED.
type FunctionRun struct {
	ID           string           `json:"id"`
	Status       string           `json:"status"`
	FunctionID   string           `json:"functionId"`
	AppID        string           `json:"appId,omitempty"`
	Function     *FunctionRef     `json:"function,omitempty"`
	EventName    string           `json:"eventName,omitempty"`
	EventIDs     []string         `json:"eventIds,omitempty"`
	IsBatch      bool             `json:"isBatch"`
	BatchID      string           `json:"batchId,omitempty"`
	CronSchedule string           `json:"cronSchedule,omitempty"`
	IsDeferred   bool             `json:"isDeferred,omitempty"`
	DeferredFrom *RunDeferredFrom `json:"deferredFrom,omitempty"`
	QueuedAt     *time.Time       `json:"queuedAt,omitempty"`
	StartedAt    *time.Time       `json:"startedAt,omitempty"`
	EndedAt      *time.Time       `json:"endedAt,omitempty"`
	DurationMs   Millis           `json:"durationMs,omitempty"`
	Output       json.RawMessage  `json:"output,omitempty"`
	Trace        *RunTraceSpan    `json:"trace,omitempty"`
}

// TraceSpanMetadata is metadata attached to a span (e.g. AI usage).
type TraceSpanMetadata struct {
	Scope     string            `json:"scope,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	Values    map[string]string `json:"values,omitempty"`
	UpdatedAt *time.Time        `json:"updatedAt,omitempty"`
	IsUser    bool              `json:"isUser,omitempty"`
}

// RunTraceSpan is one node of a run's trace tree. StepOp is one of
// RUN, SLEEP, WAIT_FOR_EVENT, INVOKE, SEND_EVENT, AI_GATEWAY, WAIT_FOR_SIGNAL.
type RunTraceSpan struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Status     string              `json:"status"`
	StepID     string              `json:"stepId,omitempty"`
	StepOp     string              `json:"stepOp,omitempty"`
	StepType   string              `json:"stepType,omitempty"`
	GroupKind  string              `json:"groupKind,omitempty"`
	Origin     string              `json:"origin,omitempty"`
	QueuedAt   *time.Time          `json:"queuedAt,omitempty"`
	StartedAt  *time.Time          `json:"startedAt,omitempty"`
	EndedAt    *time.Time          `json:"endedAt,omitempty"`
	DurationMs Millis              `json:"durationMs,omitempty"`
	Input      json.RawMessage     `json:"input,omitempty"`
	Output     json.RawMessage     `json:"output,omitempty"`
	Metadata   []TraceSpanMetadata `json:"metadata,omitempty"`
	Children   []RunTraceSpan      `json:"children,omitempty"`
}

// RunsPage is one page of function runs plus the cursor for the next page.
type RunsPage struct {
	Runs []FunctionRun `json:"runs"`
	Page Page          `json:"page"`
}
