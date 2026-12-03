package inngest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxRunsPageSize is the largest page the runs API accepts.
const MaxRunsPageSize = 100

// RunStatuses lists every run status the runs API filters on.
var RunStatuses = []string{"QUEUED", "RUNNING", "COMPLETED", "FAILED", "CANCELLED", "SKIPPED", "PAUSED"}

// ListRunsOptions configures the runs list query (GET /v2/runs).
type ListRunsOptions struct {
	First               int        // page size, 1–100 (default 20)
	After               string     // pagination cursor from a previous page
	Status              []string   // see RunStatuses
	FunctionIDs         []string   // SDK function IDs; the API requires AppIDs with them
	AppIDs              []string   // SDK app IDs (app names in the dev server)
	From                time.Time  // inclusive start of the time range (zero = unbounded)
	Until               *time.Time // inclusive end of the time range
	TimeField           string     // queuedAt (default), startedAt or endedAt
	Order               string     // DESC (default) or ASC
	Query               string     // CEL expression over event, output or error data
	IsDeferred          *bool      // only deferred (true) or non-deferred (false) runs
	IncludeOutput       bool
	IncludeDeferredFrom bool
}

func (o ListRunsOptions) query() url.Values {
	q := url.Values{}
	if o.First > 0 {
		q.Set("limit", strconv.Itoa(min(o.First, MaxRunsPageSize)))
	}
	if o.After != "" {
		q.Set("cursor", o.After)
	}
	for _, s := range o.Status {
		q.Add("status", strings.ToUpper(s))
	}
	for _, id := range o.FunctionIDs {
		q.Add("functionId", id)
	}
	for _, id := range o.AppIDs {
		q.Add("appId", id)
	}
	if !o.From.IsZero() {
		q.Set("from", o.From.UTC().Format(time.RFC3339Nano))
	}
	if o.Until != nil {
		q.Set("until", o.Until.UTC().Format(time.RFC3339Nano))
	}
	if o.TimeField != "" {
		q.Set("timeField", o.TimeField)
	}
	if o.Order != "" {
		q.Set("order", strings.ToUpper(o.Order))
	}
	if o.Query != "" {
		q.Set("query", o.Query)
	}
	if o.IsDeferred != nil {
		q.Set("isDeferred", strconv.FormatBool(*o.IsDeferred))
	}
	if o.IncludeOutput {
		q.Add("include", "output")
	}
	if o.IncludeDeferredFrom {
		q.Add("include", "deferredFrom")
	}
	return q
}

// v2Run is the wire shape of a run in the v2 API; it is flattened into FunctionRun.
type v2Run struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	App    *struct {
		ID string `json:"id"`
	} `json:"app"`
	Function *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Slug string `json:"slug"`
		App  *struct {
			ID string `json:"id"`
		} `json:"app"`
	} `json:"function"`
	Trigger *struct {
		EventName    string   `json:"eventName"`
		EventIDs     []string `json:"eventIds"`
		CronSchedule string   `json:"cronSchedule"`
		IsBatch      bool     `json:"isBatch"`
		BatchID      string   `json:"batchId"`
	} `json:"trigger"`
	QueuedAt     *time.Time       `json:"queuedAt"`
	StartedAt    *time.Time       `json:"startedAt"`
	EndedAt      *time.Time       `json:"endedAt"`
	DurationMs   Millis           `json:"durationMs"`
	Output       json.RawMessage  `json:"output"`
	IsDeferred   bool             `json:"isDeferred"`
	DeferredFrom *RunDeferredFrom `json:"deferredFrom"`
}

func (r v2Run) toFunctionRun() FunctionRun {
	run := FunctionRun{
		ID:           r.ID,
		Status:       r.Status,
		QueuedAt:     r.QueuedAt,
		StartedAt:    r.StartedAt,
		EndedAt:      r.EndedAt,
		DurationMs:   r.DurationMs,
		Output:       normalizeJSON(r.Output),
		IsDeferred:   r.IsDeferred,
		DeferredFrom: r.DeferredFrom,
	}
	if r.App != nil {
		run.AppID = r.App.ID
	}
	if r.Function != nil {
		run.FunctionID = r.Function.ID
		run.Function = &FunctionRef{ID: r.Function.ID, Name: r.Function.Name, Slug: r.Function.Slug}
		if run.AppID == "" && r.Function.App != nil {
			run.AppID = r.Function.App.ID
		}
	}
	if r.Trigger != nil {
		run.EventName = r.Trigger.EventName
		run.EventIDs = r.Trigger.EventIDs
		run.CronSchedule = r.Trigger.CronSchedule
		run.IsBatch = r.Trigger.IsBatch
		run.BatchID = r.Trigger.BatchID
	}
	return run
}

func toFunctionRuns(data []v2Run) []FunctionRun {
	runs := make([]FunctionRun, len(data))
	for i, r := range data {
		runs[i] = r.toFunctionRun()
	}
	return runs
}

// normalizeJSON drops JSON null and unwraps a JSON string that itself holds JSON
// (the dev server returns step output as an encoded string).
func normalizeJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && json.Valid([]byte(s)) {
			return json.RawMessage(s)
		}
	}
	return raw
}

// ListRuns lists function runs newest-first (or per opts.Order).
func (c *Client) ListRuns(ctx context.Context, opts ListRunsOptions) (*RunsPage, error) {
	var data []v2Run
	page, err := c.v2Get(ctx, "runs", opts.query(), &data)
	if err != nil {
		return nil, fmt.Errorf("inngest: list runs: %w", err)
	}
	result := &RunsPage{Runs: toFunctionRuns(data)}
	if page != nil {
		result.Page = *page
	}
	return result, nil
}

// GetRun fetches a single run by ID, including its output.
func (c *Client) GetRun(ctx context.Context, runID string) (*FunctionRun, error) {
	var data v2Run
	q := url.Values{"include": {"output"}}
	if _, err := c.v2Get(ctx, "runs/"+url.PathEscape(runID), q, &data); err != nil {
		return nil, fmt.Errorf("inngest: get run %s: %w", runID, err)
	}
	run := data.toFunctionRun()
	if c.devMode {
		correctDevRunStatus(&run)
	}
	return &run, nil
}

// correctDevRunStatus fixes dev servers (v1.53, v1.54) that take a single run's
// status from its latest span: a sleeping run reads COMPLETED with no endedAt.
func correctDevRunStatus(run *FunctionRun) {
	if run.EndedAt != nil || !IsTerminalRunStatus(run.Status) || strings.EqualFold(run.Status, "SKIPPED") {
		return
	}
	run.Status = "RUNNING"
	if run.StartedAt == nil {
		run.Status = "QUEUED"
	}
}

// GetRunTrace fetches the step-by-step trace tree for a run, with step input
// and output.
func (c *Client) GetRunTrace(ctx context.Context, runID string) (*RunTraceSpan, error) {
	var data struct {
		RunID    string        `json:"runId"`
		RootSpan *RunTraceSpan `json:"rootSpan"`
	}
	q := url.Values{"include": {"output"}}
	if _, err := c.v2Get(ctx, "runs/"+url.PathEscape(runID)+"/trace", q, &data); err != nil {
		return nil, fmt.Errorf("inngest: get run trace %s: %w", runID, err)
	}
	return data.RootSpan, nil
}

// CancelRun cancels an in-progress run and returns its ID. A run that already
// ended or was cancelled yields a 409 APIError (run_already_ended /
// run_already_cancelled).
func (c *Client) CancelRun(ctx context.Context, runID string) (string, error) {
	var data struct {
		RunID string `json:"runId"`
	}
	if err := c.v2Post(ctx, "runs/"+url.PathEscape(runID)+"/cancel", map[string]any{}, &data); err != nil {
		return "", fmt.Errorf("inngest: cancel run %s: %w", runID, err)
	}
	if data.RunID == "" {
		data.RunID = runID
	}
	return data.RunID, nil
}

// RerunFromStep reruns from a step (its user-defined ID), optionally with
// replacement input. Input must be a JSON array.
type RerunFromStep struct {
	StepID string          `json:"stepId"`
	Input  json.RawMessage `json:"input,omitempty"`
}

// RerunRun replays a run with its original trigger, or from a step when
// fromStep is set. Returns the new run ID.
func (c *Client) RerunRun(ctx context.Context, runID string, fromStep *RerunFromStep) (string, error) {
	body := map[string]any{}
	if fromStep != nil {
		body["fromStep"] = fromStep
	}
	var data struct {
		RunID string `json:"runId"`
	}
	if err := c.v2Post(ctx, "runs/"+url.PathEscape(runID)+"/rerun", body, &data); err != nil {
		return "", fmt.Errorf("inngest: rerun %s: %w", runID, err)
	}
	return data.RunID, nil
}

// IsTerminalRunStatus reports whether a run status is final.
func IsTerminalRunStatus(status string) bool {
	switch strings.ToUpper(status) {
	case "COMPLETED", "FAILED", "CANCELLED", "SKIPPED":
		return true
	}
	return false
}

// RunJob is a queue item still scheduled for a run (GET /v1/runs/{runId}/jobs).
type RunJob struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind,omitempty"`
	At       *time.Time      `json:"at,omitempty"`
	Position int64           `json:"position"`
	Attempt  int             `json:"attempt"`
	Raw      json.RawMessage `json:"raw,omitempty"`
}

// UnmarshalJSON maps the v1 queue fields ("JobID", "Raw") onto RunJob.
func (j *RunJob) UnmarshalJSON(b []byte) error {
	var wire struct {
		JobID    string          `json:"JobID"`
		Kind     string          `json:"kind"`
		At       *time.Time      `json:"at"`
		Position int64           `json:"position"`
		Attempt  int             `json:"attempt"`
		Raw      json.RawMessage `json:"Raw"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*j = RunJob{ID: wire.JobID, Kind: wire.Kind, At: wire.At, Position: wire.Position, Attempt: wire.Attempt, Raw: normalizeJSON(wire.Raw)}
	return nil
}

// GetRunJobs lists the queue items scheduled for a run. This is a v1 endpoint,
// so it needs a signing key.
func (c *Client) GetRunJobs(ctx context.Context, runID string) ([]RunJob, error) {
	jobs := []RunJob{}
	if err := c.v1Do(ctx, http.MethodGet, "runs/"+url.PathEscape(runID)+"/jobs", nil, nil, &jobs); err != nil {
		return nil, fmt.Errorf("inngest: get run jobs %s: %w", runID, err)
	}
	return jobs, nil
}

// ScoreExperiment ties a score to an experiment variant.
type ScoreExperiment struct {
	ID      string `json:"id"`
	Variant string `json:"variant"`
}

// Score is a named value recorded against a run (or one of its steps).
type Score struct {
	RunID      string           `json:"runId,omitempty"`
	Name       string           `json:"name"`
	Value      json.RawMessage  `json:"value"`
	StepID     string           `json:"stepId,omitempty"`
	Experiment *ScoreExperiment `json:"experiment,omitempty"`
}

// MaxScoresPerRequest is the most scores one request may carry.
const MaxScoresPerRequest = 100

// CreateScores records scores for a run (POST /v2/runs/{runId}/scores). The
// body is a bare JSON array.
func (c *Client) CreateScores(ctx context.Context, runID string, scores []Score) ([]Score, error) {
	if len(scores) == 0 || len(scores) > MaxScoresPerRequest {
		return nil, fmt.Errorf("inngest: send 1–%d scores per request, got %d", MaxScoresPerRequest, len(scores))
	}
	body := make([]Score, len(scores))
	for i, s := range scores {
		s.RunID = ""
		body[i] = s
	}
	created := []Score{}
	if err := c.v2Post(ctx, "runs/"+url.PathEscape(runID)+"/scores", body, &created); err != nil {
		return nil, fmt.Errorf("inngest: create scores for run %s: %w", runID, err)
	}
	return created, nil
}
