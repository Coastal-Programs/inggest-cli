package inngest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// v1Cancellation is the wire shape of GET /v1/cancellations.
type v1Cancellation struct {
	ID            string          `json:"id"`
	Name          *string         `json:"name"`
	AppID         string          `json:"app_id"`
	FunctionSlug  string          `json:"function_id"`
	StartedAfter  *time.Time      `json:"started_after"`
	StartedBefore *time.Time      `json:"started_before"`
	If            *string         `json:"if"`
	Kind          json.RawMessage `json:"kind"`
	CreatedAt     *time.Time      `json:"created_at"`
}

func (w v1Cancellation) toCancellation() Cancellation {
	c := Cancellation{
		ID:         w.ID,
		AppID:      w.AppID,
		FunctionID: w.FunctionSlug,
		From:       w.StartedAfter,
		Until:      w.StartedBefore,
		CreatedAt:  w.CreatedAt,
		Kind:       formatJSONScalar(w.Kind),
	}
	if w.Name != nil {
		c.Name = *w.Name
	}
	if w.If != nil {
		c.If = *w.If
	}
	return c
}

// formatJSONScalar renders a JSON string or number as text.
func formatJSONScalar(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if v := normalizeJSON(raw); v != nil {
		return string(v)
	}
	return ""
}

// ListCancellations lists the environment's bulk cancellations (GET /v1/cancellations).
// This is a v1 endpoint, so it needs a signing key.
func (c *Client) ListCancellations(ctx context.Context) ([]Cancellation, error) {
	var wire []v1Cancellation
	if err := c.v1Do(ctx, http.MethodGet, "cancellations", nil, nil, &wire); err != nil {
		return nil, fmt.Errorf("inngest: list cancellations: %w", err)
	}
	out := make([]Cancellation, len(wire))
	for i, w := range wire {
		out[i] = w.toCancellation()
	}
	return out, nil
}

// DeleteCancellation removes a bulk cancellation so it stops matching new
// runs (DELETE /v1/cancellations/{id}).
func (c *Client) DeleteCancellation(ctx context.Context, id string) error {
	if err := c.v1Do(ctx, http.MethodDelete, "cancellations/"+url.PathEscape(id), nil, nil, nil); err != nil {
		return fmt.Errorf("inngest: delete cancellation %s: %w", id, err)
	}
	return nil
}

// SendSignal resumes the run waiting on signal with data and returns that
// run's ID (POST /v1/signals). An unmatched signal is a 404.
func (c *Client) SendSignal(ctx context.Context, signal string, data any) (string, error) {
	if data == nil {
		data = map[string]any{}
	}
	var result struct {
		RunID string `json:"run_id"`
	}
	body := map[string]any{"signal": signal, "data": data}
	if err := c.v1Do(ctx, http.MethodPost, "signals", nil, body, &result); err != nil {
		return "", fmt.Errorf("inngest: send signal %s: %w", signal, err)
	}
	return result.RunID, nil
}
