package inngest

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ListEnvironments lists the account's environments (GET /v2/envs).
func (c *Client) ListEnvironments(ctx context.Context) ([]Environment, error) {
	envs, err := listAll[Environment](ctx, c, "envs", nil)
	if err != nil {
		return nil, fmt.Errorf("inngest: list environments: %w", err)
	}
	return envs, nil
}

// GetEnvironment fetches a single environment by ID or name (case-insensitive).
func (c *Client) GetEnvironment(ctx context.Context, nameOrID string) (*Environment, error) {
	envs, err := c.ListEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	return FindEnvironment(envs, nameOrID)
}

// FindEnvironment matches an ID or a case-insensitive name in a fetched list.
func FindEnvironment(envs []Environment, nameOrID string) (*Environment, error) {
	for i := range envs {
		if envs[i].ID == nameOrID || strings.EqualFold(envs[i].Name, nameOrID) {
			return &envs[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Code: "env_not_found",
		Message: fmt.Sprintf("environment %q not found", nameOrID)}
}

// CreateEnvironment creates a branch/test environment (POST /v2/envs). id is
// an optional slug; the server derives one from name otherwise.
func (c *Client) CreateEnvironment(ctx context.Context, name, id string) (*Environment, error) {
	body := map[string]any{"name": name}
	if id != "" {
		body["id"] = id
	}
	var env Environment
	if err := c.v2Post(ctx, "envs", body, &env); err != nil {
		return nil, fmt.Errorf("inngest: create environment %s: %w", name, err)
	}
	return &env, nil
}

// SetEnvironmentArchived archives or unarchives an environment (PATCH /v2/envs/{id}).
func (c *Client) SetEnvironmentArchived(ctx context.Context, id string, archived bool) (*Environment, error) {
	var env Environment
	if err := c.v2Patch(ctx, "envs/"+url.PathEscape(id), map[string]any{"isArchived": archived}, &env); err != nil {
		return nil, fmt.Errorf("inngest: update environment %s: %w", id, err)
	}
	return &env, nil
}
