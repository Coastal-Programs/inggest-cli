package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Coastal-Programs/inggest-cli/internal/cli/clierr"
	"github.com/Coastal-Programs/inggest-cli/internal/inngest"
)

// NewAPICmd returns the "api" passthrough command.
func NewAPICmd() *cobra.Command {
	var (
		method   string
		body     string
		bodyFile string
		raw      bool
	)

	cmd := &cobra.Command{
		Use:   "api <path>",
		Short: "Call any Inngest REST API endpoint with your credentials",
		Long: `Make an authenticated request to the Inngest REST API and print the response.

The path is relative to the API base URL and may include a query string, e.g.
  inngest api /v2/runs?limit=5
  inngest api /v2/runs/<run-id>/cancel -X POST
  inngest api /v2/events -X POST --body '{"name":"user.signup","data":{}}'

The body (--body or --body-file, "-" for stdin) must be JSON; a body without -X
sends a POST. Reference: https://api-docs.inngest.com. Exits non-zero on 4xx/5xx
responses (4 for 401/403, 5 for 404, 6 for 409, 7 for 429).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			method, payload, err := apiRequest(args[0], method, cmd.Flags().Changed("method"), body, bodyFile)
			if err != nil {
				return err
			}

			resp, err := newCloudClient().RawRequest(cmd.Context(), method, args[0], payload)
			if err != nil {
				return err
			}

			out := resp.Body
			if !raw && json.Valid(out) {
				var buf bytes.Buffer
				if json.Indent(&buf, out, "", "  ") == nil {
					out = buf.Bytes()
				}
			}
			if len(out) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(string(out), "\n"))
			}

			if resp.StatusCode >= http.StatusBadRequest {
				return apiStatusError(resp)
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&method, "method", "X", http.MethodGet, "HTTP method (GET, POST, PUT, PATCH, DELETE)")
	cmd.Flags().StringVar(&body, "body", "", "Request body as a JSON string")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", `Read the request body from a file ("-" for stdin)`)
	cmd.Flags().BoolVar(&raw, "raw", false, "Print the response body exactly as received")

	return cmd
}

// apiRequest validates the API path, method and body. A body without an explicit
// -X turns the default GET into a POST.
func apiRequest(path, method string, methodSet bool, body, bodyFile string) (string, []byte, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if strings.HasPrefix(path, "//") || strings.Contains(path, "://") {
		return "", nil, clierr.Usagef("path must be relative to the API base URL, got %q", path)
	}
	if _, err := url.ParseRequestURI(path); err != nil {
		return "", nil, clierr.Usagef("invalid path %q: %w", path, err)
	}
	method = strings.ToUpper(method)
	if !slices.Contains(apiMethods, method) {
		return "", nil, clierr.Usagef("invalid --method %q: use %s", method, strings.Join(apiMethods, ", "))
	}
	if body != "" && bodyFile != "" {
		return "", nil, clierr.Usagef("use either --body or --body-file, not both")
	}
	payload, err := readInput(body, bodyFile)
	if err != nil {
		return "", nil, err
	}
	if len(payload) == 0 {
		return method, nil, nil
	}
	if !json.Valid(payload) {
		return "", nil, clierr.Usagef("the request body is not valid JSON")
	}
	if method == http.MethodGet {
		if methodSet {
			return "", nil, clierr.Usagef("a GET request cannot have a body")
		}
		method = http.MethodPost
	}
	return method, payload, nil
}

// apiMethods are the methods "inngest api" accepts.
var apiMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// apiStatusError turns a non-2xx passthrough response into an APIError so the
// exit code reflects auth failures.
func apiStatusError(resp *inngest.RawResponse) error {
	apiErr := &inngest.APIError{StatusCode: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	var envelope struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Code  string          `json:"code"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if json.Unmarshal(resp.Body, &envelope) == nil {
		switch {
		case len(envelope.Errors) > 0:
			apiErr.Code = envelope.Errors[0].Code
			apiErr.Message = envelope.Errors[0].Message
		default:
			apiErr.Code = envelope.Code
			apiErr.Data = envelope.Data
			if envelope.Error != "" {
				apiErr.Message = envelope.Error
			}
		}
	}
	return apiErr
}
