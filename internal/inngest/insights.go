package inngest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// InsightsTable is a table the Insights SQL dialect can query.
type InsightsTable struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Columns     []struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		Type        string `json:"type"`
	} `json:"columns,omitempty"`
}

// ListInsightsTables lists the queryable tables (GET /v2/insights/tables).
func (c *Client) ListInsightsTables(ctx context.Context) ([]InsightsTable, error) {
	tables := []InsightsTable{}
	if _, err := c.v2Get(ctx, "insights/tables", nil, &tables); err != nil {
		return nil, fmt.Errorf("inngest: list insights tables: %w", err)
	}
	return tables, nil
}

// InsightsColumn describes one result column.
type InsightsColumn struct {
	Name      string          `json:"name"`
	Type      string          `json:"type,omitempty"`
	PathHints json.RawMessage `json:"pathHints,omitempty"`
}

// InsightsRow is one result row; values line up with the columns.
type InsightsRow struct {
	Values []json.RawMessage `json:"values"`
}

// InsightsDiagnostic is a query problem: severity is ERROR, WARNING or INFO.
type InsightsDiagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message"`
	Position *struct {
		Start   int    `json:"start"`
		End     int    `json:"end"`
		Context string `json:"context,omitempty"`
	} `json:"position,omitempty"`
}

// InsightsResult is the result of an Insights query.
type InsightsResult struct {
	Columns     []InsightsColumn     `json:"columns"`
	Rows        []InsightsRow        `json:"rows"`
	Diagnostics []InsightsDiagnostic `json:"diagnostics,omitempty"`
	Info        *struct {
		PrimaryTable string   `json:"primaryTable,omitempty"`
		Tables       []string `json:"tables,omitempty"`
		Limited      bool     `json:"limited"`
	} `json:"info,omitempty"`
}

// FatalDiagnostics returns the messages of ERROR-severity diagnostics.
func (r *InsightsResult) FatalDiagnostics() []string {
	var msgs []string
	for _, d := range r.Diagnostics {
		if strings.EqualFold(d.Severity, "ERROR") {
			msgs = append(msgs, d.Message)
		}
	}
	return msgs
}

// QueryInsights runs an Insights SQL query (POST /v2/insights/query).
func (c *Client) QueryInsights(ctx context.Context, sql string) (*InsightsResult, error) {
	var result InsightsResult
	if err := c.v2Post(ctx, "insights/query", map[string]string{"query": sql}, &result); err != nil {
		return nil, fmt.Errorf("inngest: insights query: %w", err)
	}
	if result.Rows == nil {
		result.Rows = []InsightsRow{}
	}
	return &result, nil
}

// InsightsPrompt is SQL generated from a natural-language prompt.
type InsightsPrompt struct {
	SQL     string `json:"sql"`
	Summary string `json:"summary,omitempty"`
}

// GenerateInsightsQuery turns a prompt into Insights SQL (POST /v2/insights/query/prompt).
func (c *Client) GenerateInsightsQuery(ctx context.Context, prompt string) (*InsightsPrompt, error) {
	var result InsightsPrompt
	if err := c.v2Post(ctx, "insights/query/prompt", map[string]string{"prompt": prompt}, &result); err != nil {
		return nil, fmt.Errorf("inngest: insights prompt: %w", err)
	}
	return &result, nil
}
