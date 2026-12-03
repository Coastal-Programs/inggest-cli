package inngest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

// Limits of GET /v2/events and the Event API.
const (
	MaxEventsPageSize            = 50
	MaxEventsPageSizeWithPayload = 5
	MaxEventNames                = 20
	MaxBatchEvents               = 5000
	MaxBatchBytes                = 3 << 20
	maxEventRunsPageSize         = 40
)

// ListEventsOptions configures GET /v2/events. Without From/Until the API
// returns the last hour.
type ListEventsOptions struct {
	Names          []string // exact names, up to MaxEventNames
	From           time.Time
	Until          *time.Time
	IncludePayload bool
	Limit          int // 1–50, or 1–5 with IncludePayload
	Cursor         string
}

func (o ListEventsOptions) query() url.Values {
	q := url.Values{}
	for _, n := range o.Names {
		q.Add("name", n)
	}
	if !o.From.IsZero() {
		q.Set("from", o.From.UTC().Format(time.RFC3339Nano))
	}
	if o.Until != nil {
		q.Set("until", o.Until.UTC().Format(time.RFC3339Nano))
	}
	if o.IncludePayload {
		q.Set("include", "payload")
	}
	if o.Limit > 0 {
		q.Set("limit", strconv.Itoa(o.Limit))
	}
	if o.Cursor != "" {
		q.Set("cursor", o.Cursor)
	}
	return q
}

// ListEvents lists stored events, newest first (GET /v2/events).
func (c *Client) ListEvents(ctx context.Context, opts ListEventsOptions) ([]Event, Page, error) {
	events, page, err := listPage[Event](ctx, c, "events", opts.query())
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list events: %w", err)
	}
	return events, page, nil
}

// GetEvent fetches one event by its ID (GET /v2/events/{eventId}).
func (c *Client) GetEvent(ctx context.Context, eventID string, includePayload bool) (*Event, error) {
	var q url.Values
	if includePayload {
		q = url.Values{"include": {"payload"}}
	}
	var event Event
	if _, err := c.v2Get(ctx, "events/"+url.PathEscape(eventID), q, &event); err != nil {
		return nil, fmt.Errorf("inngest: get event %s: %w", eventID, err)
	}
	return &event, nil
}

// GetEventRuns fetches the runs triggered by an event, with their output
// (GET /v2/events/{eventId}/runs; at most 40 per page).
func (c *Client) GetEventRuns(ctx context.Context, eventID string) ([]FunctionRun, error) {
	q := url.Values{"include": {"output"}, "limit": {strconv.Itoa(maxEventRunsPageSize)}}
	data, err := listAll[v2Run](ctx, c, "events/"+url.PathEscape(eventID)+"/runs", q)
	if err != nil {
		return nil, fmt.Errorf("inngest: get event runs: %w", err)
	}
	return toFunctionRuns(data), nil
}

// EventInput is an event to send.
type EventInput struct {
	Name    string `json:"name"`
	Data    any    `json:"data"`
	ID      string `json:"id,omitempty"`
	TS      int64  `json:"ts,omitempty"` // Unix milliseconds
	User    any    `json:"user,omitempty"`
	Version string `json:"v,omitempty"`
}

// SendEvent sends an event and returns its ID(s). With an event key configured
// (or in dev mode) it uses the Event API (POST {eventHost}/e/{eventKey});
// otherwise it falls back to the REST API (POST /v2/events), which is
// authenticated by the signing/API key and intended for testing and debugging.
func (c *Client) SendEvent(ctx context.Context, event EventInput) ([]string, error) {
	if c.eventKey == "" && !c.devMode {
		return c.sendEventREST(ctx, event)
	}
	body, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("inngest: marshal event: %w", err)
	}
	return c.postEventAPI(ctx, body)
}

// ErrBatchNeedsEventKey is returned by SendEvents without an event key in Cloud.
var ErrBatchNeedsEventKey = errors.New("inngest: sending a batch needs an event key " +
	"(set INNGEST_EVENT_KEY or run: inngest auth login --event-key ...), or --dev")

// SendEvents sends a batch of events through the Event API in one request.
// Each item must be a JSON object with a name.
func (c *Client) SendEvents(ctx context.Context, events []json.RawMessage) ([]string, error) {
	if c.eventKey == "" && !c.devMode {
		return nil, ErrBatchNeedsEventKey
	}
	if len(events) == 0 || len(events) > MaxBatchEvents {
		return nil, fmt.Errorf("inngest: a batch must hold 1–%d events, got %d", MaxBatchEvents, len(events))
	}
	body, err := json.Marshal(events)
	if err != nil {
		return nil, fmt.Errorf("inngest: marshal events: %w", err)
	}
	if len(body) > MaxBatchBytes {
		return nil, fmt.Errorf("inngest: batch is %d bytes; the Event API accepts at most %d", len(body), MaxBatchBytes)
	}
	return c.postEventAPI(ctx, body)
}

// postEventAPI posts an event or batch to the Event API with an ID seed, so
// the server deduplicates retried sends.
func (c *Client) postEventAPI(ctx context.Context, body []byte) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.eventURL(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("inngest: create send event request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerEventIDSeed, eventIDSeed())

	resp, err := c.doEvent(req)
	if err != nil {
		return nil, fmt.Errorf("inngest: send event: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("inngest: read send event response: %w", err)
	}

	var result struct {
		IDs   []string `json:"ids"`
		Error string   `json:"error"`
	}
	decodeErr := json.Unmarshal(respBody, &result)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{StatusCode: resp.StatusCode, Message: truncateBody(string(respBody))}
		if decodeErr == nil && result.Error != "" {
			apiErr.Message = result.Error
		}
		return nil, fmt.Errorf("inngest: send event: %w", apiErr)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("inngest: unmarshal send event response: %w", decodeErr)
	}
	return result.IDs, nil
}

// eventIDSeed builds the x-inngest-event-id-seed value the SDKs send:
// "<unix millis>,<base64 of 10 random bytes>".
func eventIDSeed() string {
	entropy := make([]byte, 10)
	_, _ = rand.Read(entropy)
	return strconv.FormatInt(time.Now().UnixMilli(), 10) + "," + base64.StdEncoding.EncodeToString(entropy)
}

func (c *Client) sendEventREST(ctx context.Context, event EventInput) ([]string, error) {
	if event.Version != "" {
		return nil, errors.New("inngest: an event version needs the Event API: configure an event key (INNGEST_EVENT_KEY)")
	}
	body := map[string]any{"name": event.Name, "data": event.Data}
	if event.ID != "" {
		body["id"] = event.ID
	}
	if event.TS != 0 {
		body["ts"] = event.TS
	}
	if event.User != nil {
		body["user"] = event.User
	}
	var data struct {
		EventID string `json:"eventId"`
	}
	if err := c.v2Post(ctx, "events", body, &data); err != nil {
		return nil, fmt.Errorf("inngest: send event: %w", err)
	}
	return []string{data.EventID}, nil
}

// ListEventSchemas lists the event types seen in the environment with the inferred
// shape of their data (GET /v2/insights/events/schemas). The dev server has no
// schema endpoint, so there the names are derived from recent events.
func (c *Client) ListEventSchemas(ctx context.Context) ([]EventSchema, error) {
	if c.devMode {
		return c.devEventTypes(ctx)
	}
	schemas, err := listAll[EventSchema](ctx, c, "insights/events/schemas", nil)
	if err != nil {
		return nil, fmt.Errorf("inngest: list event schemas: %w", err)
	}
	return schemas, nil
}

// Dev event types are derived from up to devEventTypePages pages of the last
// week's events.
const (
	devEventTypePages  = 10
	devEventTypeWindow = 7 * 24 * time.Hour
)

// devEventTypes derives distinct event names from recent dev-server events.
func (c *Client) devEventTypes(ctx context.Context) ([]EventSchema, error) {
	opts := ListEventsOptions{From: time.Now().Add(-devEventTypeWindow), Limit: MaxEventsPageSize}
	seen := map[string]bool{}
	schemas := []EventSchema{}
	for range devEventTypePages {
		events, page, err := c.ListEvents(ctx, opts)
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			if !seen[e.Name] {
				seen[e.Name] = true
				schemas = append(schemas, EventSchema{Name: e.Name})
			}
		}
		if !page.HasMore || page.Cursor == "" {
			break
		}
		opts.Cursor = page.Cursor
	}
	sort.Slice(schemas, func(i, j int) bool { return schemas[i].Name < schemas[j].Name })
	return schemas, nil
}
