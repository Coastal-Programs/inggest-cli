package inngest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// REST v1 (https://api.inngest.com/v1). Only signing keys authenticate here.
// Successful responses are {"data": ..., "metadata": {...}}; errors are
// {"code": "...", "error": "...", "data": ..., "status": N}.

// v1Do performs a v1 request and decodes the "data" field into out.
func (c *Client) v1Do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	credential, err := c.v1Credential()
	if err != nil {
		return err
	}
	req, err := c.newV1Request(ctx, method, path, q, body)
	if err != nil {
		return err
	}

	resp, err := c.doAuth(req, credential)
	if err != nil {
		return fmt.Errorf("inngest: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("inngest: read %s %s response: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("inngest: %s %s: %w", method, path, v1Error(resp.StatusCode, respBody))
	}
	if err := decodeV1Data(respBody, out); err != nil {
		return fmt.Errorf("inngest: decode %s %s response: %w", method, path, err)
	}
	return nil
}

func (c *Client) newV1Request(ctx context.Context, method, path string, q url.Values, body any) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("inngest: encode %s %s body: %w", method, path, err)
		}
		reader = bytes.NewReader(b)
	}
	u := c.restURL(path)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, fmt.Errorf("inngest: create %s %s request: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// v1Error turns a v1 error response into an APIError.
func v1Error(status int, body []byte) *APIError {
	apiErr := &APIError{StatusCode: status, Message: truncateBody(string(body))}
	var errBody struct {
		Code  string          `json:"code"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &errBody) == nil {
		apiErr.Code = errBody.Code
		apiErr.Data = errBody.Data
		if errBody.Error != "" {
			apiErr.Message = errBody.Error
		}
	}
	return apiErr
}

// decodeV1Data decodes the "data" field of a v1 response into out (nil skips).
func decodeV1Data(body []byte, out any) error {
	if out == nil {
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if len(envelope.Data) == 0 || bytes.Equal(envelope.Data, []byte("null")) {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}
