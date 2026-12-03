package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
	"github.com/Coastal-Programs/inggest-cli/pkg/output"
)

// NewInsightsCmd returns the "insights" command group.
func NewInsightsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "insights",
		Short: "Query runs and events with Insights SQL",
		Long: `Insights is a SQL dialect (based on ClickHouse) over your runs and events.
Start with "insights tables", then "insights query". In dev mode, "insights tables"
works without extra setup, "insights query" requires the dev server's --duckdb flag,
and "insights ask" is Cloud only.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newInsightsTablesCmd())
	cmd.AddCommand(newInsightsQueryCmd())
	cmd.AddCommand(newInsightsAskCmd())
	return cmd
}

type insightsTableRow struct {
	Name        string
	Columns     int
	Description string
}

func newInsightsTablesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tables",
		Short: "List the tables and columns you can query",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			tables, err := newCloudClient().ListInsightsTables(cmd.Context())
			if err != nil {
				return fmt.Errorf("listing insights tables: %w", err)
			}
			rows := make([]insightsTableRow, len(tables))
			for i, t := range tables {
				rows[i] = insightsTableRow{Name: t.Name, Columns: len(t.Columns), Description: t.Description}
			}
			return printList(tables, inngest.Page{}, rows)
		},
	}
}

func newInsightsQueryCmd() *cobra.Command {
	var file string

	cmd := &cobra.Command{
		Use:   "query [sql]",
		Short: "Run an Insights SQL query",
		Long: `Run a query given as an argument or with --file ("-" reads stdin), e.g.
  inngest insights query "SELECT name, count() FROM events GROUP BY name"

JSON output is the full result (columns, rows, diagnostics, info); text and table
output render the rows. A query with an ERROR diagnostic exits 1.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sql, err := querySQL(args, file)
			if err != nil {
				return err
			}
			result, err := newCloudClient().QueryInsights(cmd.Context(), sql)
			if err != nil {
				return fmt.Errorf("running query: %w", err)
			}
			if fatal := result.FatalDiagnostics(); len(fatal) > 0 {
				return fmt.Errorf("query failed: %s", strings.Join(fatal, "; "))
			}
			for _, d := range result.Diagnostics {
				fmt.Fprintf(os.Stderr, "%s: %s\n", strings.ToLower(d.Severity), d.Message)
			}
			if result.Info != nil && result.Info.Limited {
				fmt.Fprintln(os.Stderr, "Note: the result was capped at the row limit; add LIMIT or narrow the query.")
			}
			return printInsightsResult(result)
		},
	}

	cmd.Flags().StringVar(&file, "file", "", `Read the query from a file ("-" for stdin)`)
	return cmd
}

func querySQL(args []string, file string) (string, error) {
	switch {
	case len(args) == 1 && file != "":
		return "", clierr.Usagef("pass the query as an argument or with --file, not both")
	case len(args) == 1:
		return args[0], nil
	case file != "":
		b, err := readInput("", file)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(b)) == "" {
			return "", clierr.Usagef("the query file is empty")
		}
		return string(b), nil
	}
	return "", clierr.Usagef("pass a query, e.g. inngest insights query \"SELECT * FROM runs LIMIT 5\"")
}

// printInsightsResult prints the full result as JSON, or the rows otherwise.
func printInsightsResult(result *inngest.InsightsResult) error {
	if outFormat() == output.FormatJSON {
		return output.Print(result, outFormat())
	}
	headers := make([]string, len(result.Columns))
	for i, c := range result.Columns {
		headers[i] = c.Name
	}
	if outFormat() == output.FormatText {
		for i, row := range result.Rows {
			if i > 0 {
				fmt.Println()
			}
			for j, v := range row.Values {
				fmt.Printf("%s: %s\n", columnName(headers, j), insightsCell(v))
			}
		}
		return nil
	}
	for _, row := range result.Rows {
		for i := len(headers); i < len(row.Values); i++ {
			headers = append(headers, columnName(headers, i))
		}
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, row := range result.Rows {
		cells := make([]string, len(row.Values))
		for j, v := range row.Values {
			cells[j] = insightsCell(v)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

func columnName(headers []string, i int) string {
	if i < len(headers) {
		return headers[i]
	}
	return fmt.Sprintf("column%d", i+1)
}

// insightsCell renders strings bare and everything else as compact JSON.
func insightsCell(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil { // JSON null also lands here, as ""
		return s
	}
	return string(v)
}

func newInsightsAskCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ask <prompt>",
		Short: "Turn a question into Insights SQL",
		Long: `Generate an Insights query from plain language and print the SQL and a summary.
Run it with: inngest insights query "<sql>"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := newCloudClient().GenerateInsightsQuery(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("generating query: %w", err)
			}
			return output.Print(result, outFormat())
		},
	}
}
