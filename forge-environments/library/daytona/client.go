package daytona

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	maxResponseBytes = 1 << 20
	maxMessageBytes  = 200
	sourceHeader     = "forge-tools"
)

// APIError is a non-2xx Daytona response. It wraps environments.ErrNotFound
// for 404 and environments.ErrConflict for 409. Message never holds the API key.
type APIError struct {
	Status  int
	Message string
}

// Error describes the status and the vendor message.
func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("daytona: status %d", e.Status)
	}

	return fmt.Sprintf("daytona: status %d: %s", e.Status, e.Message)
}

// Unwrap maps the status to a broker error, if any.
func (e *APIError) Unwrap() error {
	switch e.Status {
	case http.StatusNotFound:
		return environments.ErrNotFound
	case http.StatusConflict:
		return environments.ErrConflict
	default:
		return nil
	}
}

// Client is an authenticated Daytona API connection. It is safe for
// concurrent use and adds the API key only to outgoing request headers.
type Client struct {
	cfg settings
}

// NewClient validates cfg and returns a Client. A missing API key or an
// insecure URL fails with ErrConfig before any request.
func NewClient(cfg Config) (*Client, error) {
	s, err := cfg.resolve()
	if err != nil {
		return nil, err
	}

	return &Client{cfg: s}, nil
}

// API sends an authenticated JSON request to path under the API URL, such as
// "/sandbox/ID/ports/3000/preview-url". It encodes in when non-nil and
// decodes the response into out when non-nil.
func (c *Client) API(ctx context.Context, method, path string, in, out any) error {
	return c.do(ctx, method, c.cfg.apiURL.String()+path, in, out)
}

// Toolbox sends an authenticated JSON request to path under the sandbox's
// toolbox API, used for remote work such as running processes.
func (c *Client) Toolbox(ctx context.Context, sb Sandbox, method, path string, in, out any) error {
	base, err := toolboxBase(sb)
	if err != nil {
		return err
	}

	return c.do(ctx, method, base+path, in, out)
}

func toolboxBase(sb Sandbox) (string, error) {
	if sb.ID == "" || sb.ToolboxProxyURL == "" {
		return "", fmt.Errorf("%w: daytona sandbox has no toolbox url", environments.ErrProvider)
	}

	u, err := parseBaseURL(sb.ToolboxProxyURL, "")
	if err != nil {
		return "", fmt.Errorf("%w: daytona toolbox url is not https", environments.ErrProvider)
	}

	return u.String() + "/" + url.PathEscape(sb.ID), nil
}

func (c *Client) do(ctx context.Context, method, target string, in, out any) error {
	req, err := c.newRequest(ctx, method, target, in)
	if err != nil {
		return err
	}

	resp, err := c.cfg.http.Do(req)
	if err != nil {
		return c.transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return c.transportError(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{Status: resp.StatusCode, Message: c.message(body)}
	}
	if out == nil || len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if err = json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: daytona returned malformed JSON", environments.ErrProvider)
	}

	return nil
}

func (c *Client) newRequest(ctx context.Context, method, target string, in any) (*http.Request, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("%w: encode request: %w", environments.ErrInvalid, err)
		}
		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", environments.ErrInvalid)
	}

	req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Daytona-Source", sourceHeader)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.orgID != "" {
		req.Header.Set("X-Daytona-Organization-ID", c.cfg.orgID)
	}

	return req, nil
}

// transportError keeps context errors matchable and redacts the key in case a
// transport echoes request details.
func (c *Client) transportError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("daytona: request interrupted: %w", contextCause(err))
	}

	return fmt.Errorf("daytona: request failed: %s", c.redact(err.Error()))
}

func contextCause(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}

	return context.DeadlineExceeded
}

func (c *Client) message(body []byte) string {
	var parsed struct {
		Message any `json:"message"`
	}

	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &parsed) == nil && parsed.Message != nil {
		msg = fmt.Sprint(parsed.Message)
	}
	msg = c.redact(msg)
	if len(msg) > maxMessageBytes {
		msg = msg[:maxMessageBytes]
	}

	return strings.ToValidUTF8(msg, "")
}

func (c *Client) redact(s string) string {
	return strings.ReplaceAll(s, c.cfg.apiKey, redacted)
}
