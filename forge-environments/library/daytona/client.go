package daytona

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	maxResponseBytes         = 1 << 20
	maxWorkloadResponseBytes = 8 << 20
	maxMessageBytes          = 200
	sourceHeader             = "forge-tools"
)

// APIError is a non-2xx Daytona response. It wraps environments.ErrNotFound
// for 404, environments.ErrConflict for 409, and environments.ErrProvider for
// other statuses. Message never holds the API key.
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

// Unwrap maps the status to a broker error.
func (e *APIError) Unwrap() error {
	switch e.Status {
	case http.StatusNotFound:
		return environments.ErrNotFound
	case http.StatusConflict:
		return environments.ErrConflict
	default:
		return environments.ErrProvider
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

// UploadFile uploads content to destPath inside sb through the sandbox's
// toolbox API.
func (c *Client) UploadFile(ctx context.Context, sb Sandbox, destPath string, content []byte) error {
	base, err := toolboxBase(sb)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", path.Base(destPath))
	if err != nil {
		return fmt.Errorf("%w: encode upload: %w", environments.ErrInvalid, err)
	}
	if _, err = part.Write(content); err != nil {
		return fmt.Errorf("%w: encode upload: %w", environments.ErrInvalid, err)
	}
	if err = mw.Close(); err != nil {
		return fmt.Errorf("%w: encode upload: %w", environments.ErrInvalid, err)
	}

	target := base + "/files/upload?path=" + url.QueryEscape(destPath)
	return c.doRaw(ctx, http.MethodPost, target, mw.FormDataContentType(), &buf, maxResponseBytes, false, nil)
}

// CreateSession creates a named process session inside sb.
func (c *Client) CreateSession(ctx context.Context, sb Sandbox, sessionID string) error {
	req := struct {
		SessionID string `json:"sessionId"`
	}{SessionID: sessionID}
	return c.Toolbox(ctx, sb, http.MethodPost, "/process/session", req, nil)
}

// ExecuteSession runs a command inside an existing toolbox process session.
func (c *Client) ExecuteSession(
	ctx context.Context,
	sb Sandbox,
	sessionID string,
	req SessionExecuteRequest,
) (SessionExecuteResponse, error) {
	base, err := toolboxBase(sb)
	if err != nil {
		return SessionExecuteResponse{}, err
	}

	var resp SessionExecuteResponse
	target := base + "/process/session/" + url.PathEscape(sessionID) + "/exec"
	if err = c.doJSON(ctx, http.MethodPost, target, req, maxWorkloadResponseBytes, true, &resp); err != nil {
		return SessionExecuteResponse{}, err
	}

	return resp, nil
}

// DeleteSession terminates a toolbox process session and its processes.
func (c *Client) DeleteSession(ctx context.Context, sb Sandbox, sessionID string) error {
	return c.Toolbox(ctx, sb, http.MethodDelete, "/process/session/"+url.PathEscape(sessionID), nil, nil)
}

func (c *Client) do(ctx context.Context, method, target string, in, out any) error {
	return c.doJSON(ctx, method, target, in, maxResponseBytes, false, out)
}

func (c *Client) doJSON(ctx context.Context, method, target string, in any, maxBytes int64, longRunning bool, out any) error {
	var body io.Reader
	var contentType string
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("%w: encode request: %w", environments.ErrInvalid, err)
		}
		body = bytes.NewReader(data)
		contentType = "application/json"
	}

	return c.doRaw(ctx, method, target, contentType, body, maxBytes, longRunning, out)
}

func (c *Client) doRaw(
	ctx context.Context,
	method, target, contentType string,
	body io.Reader,
	maxBytes int64,
	longRunning bool,
	out any,
	extraSecrets ...string,
) error {
	req, err := c.newRequest(ctx, method, target, contentType, body)
	if err != nil {
		return err
	}

	resp, err := c.httpClient(ctx, longRunning).Do(req)
	if err != nil {
		return c.transportError(err, extraSecrets...)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return c.transportError(err, extraSecrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{Status: resp.StatusCode, Message: c.messageWith(data, extraSecrets...)}
	}
	if int64(len(data)) > maxBytes {
		return fmt.Errorf("%w: daytona response exceeded size limit", environments.ErrProvider)
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err = json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: daytona returned malformed JSON", environments.ErrProvider)
	}

	return nil
}

// httpClient returns c.cfg.http, or a shallow copy without Client.Timeout when
// a long-running workload already carries a caller deadline in ctx.
func (c *Client) httpClient(ctx context.Context, longRunning bool) *http.Client {
	if !longRunning {
		return c.cfg.http
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		return c.cfg.http
	}

	cp := *c.cfg.http
	cp.Timeout = 0
	return &cp
}

func (c *Client) newRequest(ctx context.Context, method, target, contentType string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", environments.ErrInvalid)
	}

	req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Daytona-Source", sourceHeader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.cfg.orgID != "" {
		req.Header.Set("X-Daytona-Organization-ID", c.cfg.orgID)
	}

	return req, nil
}

// transportError keeps context errors matchable and redacts credentials and
// sensitive tokens in case a transport echoes request URLs or headers.
func (c *Client) transportError(err error, extraSecrets ...string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("daytona: request interrupted: %w", contextCause(err))
	}

	return fmt.Errorf("%w: daytona request failed: %s", environments.ErrProvider, c.redactWith(err.Error(), extraSecrets...))
}

func contextCause(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}

	return context.DeadlineExceeded
}

func (c *Client) message(body []byte) string {
	return c.messageWith(body)
}

func (c *Client) messageWith(body []byte, extraSecrets ...string) string {
	var parsed struct {
		Message any `json:"message"`
	}

	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &parsed) == nil && parsed.Message != nil {
		msg = fmt.Sprint(parsed.Message)
	}
	msg = c.redactWith(msg, extraSecrets...)
	if len(msg) > maxMessageBytes {
		msg = msg[:maxMessageBytes]
	}

	return strings.ToValidUTF8(msg, "")
}

func (c *Client) redact(s string) string {
	return strings.ReplaceAll(s, c.cfg.apiKey, redacted)
}

func (c *Client) redactWith(s string, extraSecrets ...string) string {
	out := c.redact(s)
	for _, secret := range extraSecrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, redacted)
		}
	}

	return out
}
