package inngest

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// Account is the account that owns the credential (GET /v2/account).
type Account struct {
	ID        string     `json:"id"`
	Email     string     `json:"email,omitempty"`
	Name      string     `json:"name,omitempty"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// GetAccount fetches the account the credential belongs to. It is also the
// cheapest way to check a credential.
func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	var account Account
	if _, err := c.v2Get(ctx, "account", nil, &account); err != nil {
		return nil, fmt.Errorf("inngest: get account: %w", err)
	}
	return &account, nil
}

// AccountUsage is the current billing period's usage (GET /v2/account/usage).
type AccountUsage struct {
	Executions      Int64      `json:"executions"`
	ExecutionsLimit *Int64     `json:"executionsLimit,omitempty"`
	PeriodStart     *time.Time `json:"periodStart,omitempty"`
	PeriodEnd       *time.Time `json:"periodEnd,omitempty"`
	ExecutionCap    *struct {
		Limit    Int64 `json:"limit"`
		Enforced bool  `json:"enforced"`
	} `json:"executionCap,omitempty"`
	Seats *struct {
		Used  Int64  `json:"used"`
		Limit *Int64 `json:"limit,omitempty"`
	} `json:"seats,omitempty"`
	Limits *struct {
		ConcurrentSteps *Int64 `json:"concurrentSteps,omitempty"`
		Workers         *Int64 `json:"workers,omitempty"`
	} `json:"limits,omitempty"`
}

// GetAccountUsage fetches the account's usage for the current billing period.
func (c *Client) GetAccountUsage(ctx context.Context) (*AccountUsage, error) {
	var usage AccountUsage
	if _, err := c.v2Get(ctx, "account/usage", nil, &usage); err != nil {
		return nil, fmt.Errorf("inngest: get account usage: %w", err)
	}
	return &usage, nil
}

// Key is an event key or signing key. Key holds the secret itself.
type Key struct {
	Type        string     `json:"type"` // event or signing
	ID          string     `json:"id"`
	Name        string     `json:"name,omitempty"`
	Environment string     `json:"environment,omitempty"`
	Key         string     `json:"key"`
	CreatedAt   *time.Time `json:"createdAt,omitempty"`
}

// ListKeys lists the account's keys of one type: "event" (GET /v2/keys/events)
// or "signing" (GET /v2/keys/signing).
func (c *Client) ListKeys(ctx context.Context, keyType string) ([]Key, error) {
	path := map[string]string{"event": "keys/events", "signing": "keys/signing"}[keyType]
	if path == "" {
		return nil, fmt.Errorf("inngest: unknown key type %q", keyType)
	}
	keys, err := listAll[Key](ctx, c, path, nil)
	if err != nil {
		return nil, fmt.Errorf("inngest: list %s keys: %w", keyType, err)
	}
	for i := range keys {
		keys[i].Type = keyType
	}
	return keys, nil
}

// EventFilter allows or denies event names on a webhook: filter is ALLOW or DENY.
type EventFilter struct {
	Events []string `json:"events"`
	Filter string   `json:"filter,omitempty"`
}

// Webhook is an inbound webhook that turns HTTP requests into events.
type Webhook struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	URL         string       `json:"url"`
	Transform   string       `json:"transform"`
	Response    string       `json:"response,omitempty"`
	EventFilter *EventFilter `json:"eventFilter,omitempty"`
	Environment string       `json:"environment,omitempty"`
	CreatedAt   *time.Time   `json:"createdAt,omitempty"`
	UpdatedAt   *time.Time   `json:"updatedAt,omitempty"`
}

// ListWebhooks lists one page of webhooks (GET /v2/webhooks).
func (c *Client) ListWebhooks(ctx context.Context, opts ListOptions) ([]Webhook, Page, error) {
	hooks, page, err := listPage[Webhook](ctx, c, "webhooks", opts.query())
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list webhooks: %w", err)
	}
	return hooks, page, nil
}

// WebhookInput creates a webhook. Transform is the JavaScript that maps a
// request to an event; Response optionally shapes the HTTP reply.
type WebhookInput struct {
	Name        string       `json:"name"`
	Transform   string       `json:"transform"`
	Response    string       `json:"response,omitempty"`
	EventFilter *EventFilter `json:"eventFilter,omitempty"`
}

// CreateWebhook creates a webhook (POST /v2/webhooks).
func (c *Client) CreateWebhook(ctx context.Context, in WebhookInput) (*Webhook, error) {
	var hook Webhook
	if err := c.v2Post(ctx, "webhooks", in, &hook); err != nil {
		return nil, fmt.Errorf("inngest: create webhook: %w", err)
	}
	return &hook, nil
}

// WebhookUpdate changes a webhook's name and/or transform; empty fields are kept.
type WebhookUpdate struct {
	Name      string `json:"name,omitempty"`
	Transform string `json:"transform,omitempty"`
}

// UpdateWebhook updates a webhook (POST /v2/webhooks/{id}).
func (c *Client) UpdateWebhook(ctx context.Context, id string, in WebhookUpdate) (*Webhook, error) {
	var hook Webhook
	if err := c.v2Post(ctx, "webhooks/"+url.PathEscape(id), in, &hook); err != nil {
		return nil, fmt.Errorf("inngest: update webhook %s: %w", id, err)
	}
	return &hook, nil
}
