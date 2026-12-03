package inngest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

func functionPath(appID, functionID string) string {
	// Let the server resolve legacy slugs without changing exact SDK IDs.
	return "apps/" + url.PathEscape(appID) + "/functions/" + url.PathEscape(functionID)
}

// ListAppFunctions lists the functions of one app (GET /v2/apps/{appId}/functions).
func (c *Client) ListAppFunctions(ctx context.Context, appID string) ([]Function, error) {
	functions, err := listAll[Function](ctx, c, "apps/"+url.PathEscape(appID)+"/functions", nil)
	if err != nil {
		return nil, fmt.Errorf("inngest: list functions for app %s: %w", appID, err)
	}
	return functions, nil
}

// ListFunctions lists every function across all active apps in the environment.
// The v2 API scopes functions to apps, so this is one request per app.
func (c *Client) ListFunctions(ctx context.Context) ([]Function, error) {
	apps, err := c.ListApps(ctx, false)
	if err != nil {
		return nil, err
	}

	functions := []Function{}
	for i := range apps {
		fns, err := c.ListAppFunctions(ctx, apps[i].ID)
		if err != nil {
			return nil, err
		}
		for j := range fns {
			// The v2 function payload only carries an app ID; attach the full app.
			app := apps[i]
			fns[j].App = &app
		}
		functions = append(functions, fns...)
	}
	return functions, nil
}

// MatchesFunction reports whether ref names fn: its ID, its slug, or the
// legacy app-prefixed "{appId}-{functionId}" form.
func MatchesFunction(fn Function, ref string) bool {
	if fn.ID == ref || fn.Slug == ref {
		return true
	}
	return fn.App != nil && fn.App.ID+"-"+fn.ID == ref
}

// GetFunction finds a function by slug or ID across all apps.
func (c *Client) GetFunction(ctx context.Context, slugOrID string) (*Function, error) {
	functions, err := c.ListFunctions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range functions {
		if MatchesFunction(functions[i], slugOrID) {
			return &functions[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "not_found",
		Message: fmt.Sprintf("function %q not found in any app", slugOrID)}
}

// GetAppFunction fetches one function directly (GET /v2/apps/{appId}/functions/{functionId}).
func (c *Client) GetAppFunction(ctx context.Context, appID, functionID string) (*Function, error) {
	var fn Function
	if _, err := c.v2Get(ctx, functionPath(appID, functionID), nil, &fn); err != nil {
		return nil, fmt.Errorf("inngest: get function %s: %w", functionID, err)
	}
	if fn.App == nil {
		fn.App = &App{ID: appID}
	}
	return &fn, nil
}

// InvokeResult is the response of a function invocation. Duplicate is set when
// the idempotency key matched an earlier invocation; RunID is then that run.
type InvokeResult struct {
	RunID       string     `json:"runId"`
	Duplicate   bool       `json:"duplicate,omitempty"`
	QueuedAt    *time.Time `json:"queuedAt,omitempty"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	Result      string     `json:"result,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// InvokeFunction invokes a function with the given event data
// (POST /v2/apps/{appId}/functions/{functionId}/invoke). idempotencyKey is optional.
func (c *Client) InvokeFunction(ctx context.Context, appID, functionID string, data any, idempotencyKey string) (*InvokeResult, error) {
	if data == nil {
		data = map[string]any{}
	}
	body := map[string]any{"data": data}
	if idempotencyKey != "" {
		body["idempotencyKey"] = idempotencyKey
	}

	var result InvokeResult
	if err := c.v2Post(ctx, functionPath(appID, functionID)+"/invoke", body, &result); err != nil {
		if apiErr, ok := AsAPIError(err); ok && apiErr.StatusCode == http.StatusConflict && len(apiErr.Data) > 0 {
			var earlier InvokeResult
			if json.Unmarshal(apiErr.Data, &earlier) == nil && earlier.RunID != "" {
				earlier.Duplicate = true
				return &earlier, nil
			}
		}
		return nil, fmt.Errorf("inngest: invoke function %s: %w", functionID, err)
	}
	return &result, nil
}

// SetFunctionPaused pauses or resumes one function
// (POST /v2/apps/{appId}/functions/{functionId}/pause|resume, no body).
func (c *Client) SetFunctionPaused(ctx context.Context, appID, functionID string, paused bool) (*Function, error) {
	action := pauseAction(paused)
	var fn Function
	if err := c.v2Post(ctx, functionPath(appID, functionID)+"/"+action, nil, &fn); err != nil {
		return nil, fmt.Errorf("inngest: %s function %s: %w", action, functionID, err)
	}
	return &fn, nil
}

func pauseAction(paused bool) string {
	if paused {
		return "pause"
	}
	return "resume"
}

// FunctionPauseResult is one item of a bulk pause/resume: either the updated
// function or the error for that ID.
type FunctionPauseResult struct {
	FunctionID string    `json:"functionId"`
	Function   *Function `json:"function,omitempty"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// SetFunctionsPaused pauses or resumes up to 500 functions of one app
// (POST /v2/apps/{appId}/functions/pause|resume). Per-function failures are
// reported in the results, not as an error.
func (c *Client) SetFunctionsPaused(ctx context.Context, appID string, functionIDs []string, paused bool) ([]FunctionPauseResult, error) {
	action := pauseAction(paused)
	results := []FunctionPauseResult{}
	body := map[string]any{"functionIds": functionIDs}
	if err := c.v2Post(ctx, "apps/"+url.PathEscape(appID)+"/functions/"+action, body, &results); err != nil {
		return nil, fmt.Errorf("inngest: %s functions: %w", action, err)
	}
	return results, nil
}

// ReplayInput selects the runs a bulk replay re-executes. Statuses are ALL,
// COMPLETED, FAILED, CANCELLED or SKIPPED_PAUSED.
type ReplayInput struct {
	Name     string    `json:"name"`
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	Statuses []string  `json:"statuses"`
}

// Replay is a created bulk replay.
type Replay struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	FunctionID string     `json:"functionId"`
	From       *time.Time `json:"from,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
	Statuses   []string   `json:"statuses,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
}

// CreateReplay replays a function's runs queued in a time range
// (POST /v2/apps/{appId}/functions/{functionId}/replays).
func (c *Client) CreateReplay(ctx context.Context, appID, functionID string, in ReplayInput) (*Replay, error) {
	var replay Replay
	if err := c.v2Post(ctx, functionPath(appID, functionID)+"/replays", in, &replay); err != nil {
		return nil, fmt.Errorf("inngest: replay function %s: %w", functionID, err)
	}
	return &replay, nil
}

// CancellationInput selects the runs a bulk cancellation stops.
type CancellationInput struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
	If    string    `json:"if,omitempty"`
	Name  string    `json:"name,omitempty"`
}

// Cancellation is a bulk cancellation. Created ones come from the v2 API;
// listed ones from v1, where AppID is the app's internal UUID.
type Cancellation struct {
	ID         string     `json:"id"`
	AppID      string     `json:"appId,omitempty"`
	FunctionID string     `json:"functionId,omitempty"`
	Name       string     `json:"name,omitempty"`
	From       *time.Time `json:"from,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
	If         string     `json:"if,omitempty"`
	Kind       string     `json:"kind,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
}

// CancelFunctionRuns cancels a function's runs started in a time range,
// optionally only those matching an expression
// (POST /v2/apps/{appId}/functions/{functionId}/cancellations).
func (c *Client) CancelFunctionRuns(ctx context.Context, appID, functionID string, in CancellationInput) (*Cancellation, error) {
	var cancellation Cancellation
	if err := c.v2Post(ctx, functionPath(appID, functionID)+"/cancellations", in, &cancellation); err != nil {
		return nil, fmt.Errorf("inngest: cancel runs of function %s: %w", functionID, err)
	}
	return &cancellation, nil
}
