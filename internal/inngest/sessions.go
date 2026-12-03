package inngest

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// TimeRange bounds list queries; zero/nil ends are left to the API default.
type TimeRange struct {
	From  time.Time
	Until *time.Time
}

func (r TimeRange) addTo(q url.Values) {
	if !r.From.IsZero() {
		q.Set("from", r.From.UTC().Format(time.RFC3339Nano))
	}
	if r.Until != nil {
		q.Set("until", r.Until.UTC().Format(time.RFC3339Nano))
	}
}

// SessionKey is a session key in use (e.g. "conversationId").
type SessionKey struct {
	ID        string     `json:"id"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
}

// SessionGroup is one session: the runs sharing a session key value.
type SessionGroup struct {
	ID             string        `json:"id"`
	RunCount       int           `json:"runCount"`
	FailedRunCount int           `json:"failedRunCount"`
	FailureRate    float64       `json:"failureRate"`
	LastActiveAt   *time.Time    `json:"lastActiveAt,omitempty"`
	Functions      []FunctionRef `json:"functions,omitempty"`
}

// SessionRun is a run in a session.
type SessionRun struct {
	ID        string       `json:"id"`
	Status    string       `json:"status"`
	Function  *FunctionRef `json:"function,omitempty"`
	EventName string       `json:"eventName,omitempty"`
	QueuedAt  *time.Time   `json:"queuedAt,omitempty"`
	StartedAt *time.Time   `json:"startedAt,omitempty"`
	EndedAt   *time.Time   `json:"endedAt,omitempty"`
}

// ListSessionKeys lists session keys, optionally matching search (GET /v2/sessions).
func (c *Client) ListSessionKeys(ctx context.Context, search string, opts ListOptions) ([]SessionKey, Page, error) {
	q := opts.query()
	if search != "" {
		q.Set("search", search)
	}
	keys, page, err := listPage[SessionKey](ctx, c, "sessions", q)
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list session keys: %w", err)
	}
	return keys, page, nil
}

// ListSessions lists the sessions of one key (GET /v2/sessions/{key}).
func (c *Client) ListSessions(ctx context.Context, key, search string, tr TimeRange, opts ListOptions) ([]SessionGroup, Page, error) {
	q := opts.query()
	if search != "" {
		q.Set("search", search)
	}
	tr.addTo(q)
	sessions, page, err := listPage[SessionGroup](ctx, c, "sessions/"+url.PathEscape(key), q)
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list sessions for %s: %w", key, err)
	}
	return sessions, page, nil
}

// ListSessionRuns lists the runs of one session (GET /v2/sessions/{key}/{id}/runs).
// The session ID may contain slashes.
func (c *Client) ListSessionRuns(ctx context.Context, key, id string, tr TimeRange, opts ListOptions) ([]SessionRun, Page, error) {
	q := opts.query()
	tr.addTo(q)
	path := "sessions/" + url.PathEscape(key) + "/" + escapePath(id) + "/runs"
	runs, page, err := listPage[SessionRun](ctx, c, path, q)
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list runs of session %s: %w", id, err)
	}
	return runs, page, nil
}

// Experiment summarises an experiment seen on a function.
type Experiment struct {
	ID                string       `json:"id"`
	Function          *FunctionRef `json:"function,omitempty"`
	SelectionStrategy string       `json:"selectionStrategy,omitempty"`
	Variants          []string     `json:"variants,omitempty"`
	VariantCount      int          `json:"variantCount"`
	TotalRuns         int          `json:"totalRuns"`
	FirstSeen         *time.Time   `json:"firstSeen,omitempty"`
	LastSeen          *time.Time   `json:"lastSeen,omitempty"`
}

// ExperimentDetail is an experiment's per-variant metrics.
type ExperimentDetail struct {
	ID                string `json:"id"`
	SelectionStrategy string `json:"selectionStrategy,omitempty"`
	Variants          []struct {
		VariantName string `json:"variantName"`
		RunCount    int    `json:"runCount"`
		Metrics     []struct {
			Key string  `json:"key"`
			Avg float64 `json:"avg"`
			Min float64 `json:"min"`
			Max float64 `json:"max"`
		} `json:"metrics,omitempty"`
	} `json:"variants"`
	VariantWeights []struct {
		VariantName string  `json:"variantName"`
		Weight      float64 `json:"weight"`
	} `json:"variantWeights,omitempty"`
	FirstSeen *time.Time `json:"firstSeen,omitempty"`
	LastSeen  *time.Time `json:"lastSeen,omitempty"`
}

// ListExperiments lists experiments, for one function when appID and
// functionID are both set (GET /v2/apps/{app}/functions/{fn}/experiments),
// otherwise across the environment (GET /v2/experiments).
func (c *Client) ListExperiments(ctx context.Context, appID, functionID string, tr TimeRange, opts ListOptions) ([]Experiment, Page, error) {
	q := opts.query()
	tr.addTo(q)
	path := "experiments"
	switch {
	case appID != "" && functionID != "":
		path = functionPath(appID, functionID) + "/experiments"
	case appID != "":
		q.Set("appId", appID)
	}
	experiments, page, err := listPage[Experiment](ctx, c, path, q)
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list experiments: %w", err)
	}
	return experiments, page, nil
}

// GetExperiment fetches one experiment's metrics, optionally for a single
// variant (GET /v2/apps/{app}/functions/{fn}/experiments/{id}).
func (c *Client) GetExperiment(ctx context.Context, appID, functionID, experimentID, variant string, tr TimeRange) (*ExperimentDetail, error) {
	q := url.Values{}
	if variant != "" {
		q.Set("variant", variant)
	}
	tr.addTo(q)
	path := functionPath(appID, functionID) + "/experiments/" + escapePath(experimentID)
	var detail ExperimentDetail
	if _, err := c.v2Get(ctx, path, q, &detail); err != nil {
		return nil, fmt.Errorf("inngest: get experiment %s: %w", experimentID, err)
	}
	return &detail, nil
}
