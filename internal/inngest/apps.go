package inngest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// maxListPages bounds cursor-following loops so a misbehaving API cannot hang the CLI.
const maxListPages = 50

// v2 list endpoints accept limit ≤ 100.
const v2ListPageSize = 100

// ListApps lists apps in the current environment (GET /v2/apps).
// Pass archived=true to list archived apps instead of active ones.
func (c *Client) ListApps(ctx context.Context, archived bool) ([]App, error) {
	q := url.Values{}
	if archived {
		q.Set("archived", "true")
	}
	apps, err := listAll[App](ctx, c, "apps", q)
	if err != nil {
		return nil, fmt.Errorf("inngest: list apps: %w", err)
	}
	return apps, nil
}

// GetApp fetches a single app by ID (GET /v2/apps/{appId}).
func (c *Client) GetApp(ctx context.Context, appID string) (*App, error) {
	var app App
	if _, err := c.v2Get(ctx, "apps/"+url.PathEscape(appID), nil, &app); err != nil {
		return nil, fmt.Errorf("inngest: get app %s: %w", appID, err)
	}
	return &app, nil
}

// SyncResult is the outcome of an app sync request: status is success,
// duplicate, pending or error.
type SyncResult struct {
	ID     string     `json:"id"`
	AppID  string     `json:"appId"`
	Status string     `json:"status"`
	Error  *SyncError `json:"error,omitempty"`
}

// SyncApp triggers a sync of the app at serveURL (POST /v2/apps/{appId}/syncs).
// A failed sync (422) returns the sync result together with the error.
func (c *Client) SyncApp(ctx context.Context, appID, serveURL string) (*SyncResult, error) {
	var result SyncResult
	body := map[string]any{"url": serveURL}
	if err := c.v2Post(ctx, "apps/"+url.PathEscape(appID)+"/syncs", body, &result); err != nil {
		var failed *SyncResult
		if apiErr, ok := AsAPIError(err); ok && len(apiErr.Data) > 0 {
			var r SyncResult
			if json.Unmarshal(apiErr.Data, &r) == nil {
				failed = &r
			}
		}
		return failed, fmt.Errorf("inngest: sync app %s: %w", appID, err)
	}
	return &result, nil
}

// ListAppSyncs lists an app's sync history, newest first (GET /v2/apps/{appId}/syncs).
func (c *Client) ListAppSyncs(ctx context.Context, appID string, opts ListOptions) ([]Sync, Page, error) {
	syncs, page, err := listPage[Sync](ctx, c, "apps/"+url.PathEscape(appID)+"/syncs", opts.query())
	if err != nil {
		return nil, Page{}, fmt.Errorf("inngest: list syncs for app %s: %w", appID, err)
	}
	return syncs, page, nil
}

// GetAppSync fetches one sync (GET /v2/apps/{appId}/syncs/{syncId}).
func (c *Client) GetAppSync(ctx context.Context, appID, syncID string) (*Sync, error) {
	var sync Sync
	path := "apps/" + url.PathEscape(appID) + "/syncs/" + url.PathEscape(syncID)
	if _, err := c.v2Get(ctx, path, nil, &sync); err != nil {
		return nil, fmt.Errorf("inngest: get sync %s: %w", syncID, err)
	}
	return &sync, nil
}
