package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgerest"
)

// pageSize is GitHub's largest environment page.
const pageSize = 100

// List discovers a repository's environments, up to MaxEnvironments.
func (c *Client) List(ctx context.Context, r RepositoryRef) ([]Environment, error) {
	s, base, err := c.resolve(r)
	if err != nil {
		return nil, err
	}

	out := []Environment{}
	for page := 1; ; page++ {
		items, more, err := listPage(ctx, s, base, page)
		if err != nil {
			return nil, err
		}

		for _, raw := range items {
			e, err := decode(raw, r)
			if err != nil {
				return nil, err
			}

			out = append(out, e)
		}

		if len(out) > MaxEnvironments || (more && page*pageSize >= MaxEnvironments) {
			return nil, ErrTooLarge
		}
		if !more {
			return out, nil
		}
	}
}

// listPage reads one page and reports whether a next page exists.
// Only the Link header's presence is used; its URL is not followed.
func listPage(ctx context.Context, s Source, base string, page int) ([]json.RawMessage, bool, error) {
	q := url.Values{
		"per_page": {strconv.Itoa(pageSize)},
		"page":     {strconv.Itoa(page)},
	}

	var body struct {
		Environments []json.RawMessage `json:"environments"`
	}
	h, err := forgerest.Do(ctx, s.Session, http.MethodGet, base+"/environments?"+q.Encode(), nil, &body)
	if err != nil {
		return nil, false, upstream(err)
	}
	if body.Environments == nil {
		return nil, false, errors.New("native: missing environments array")
	}
	if len(body.Environments) > pageSize {
		return nil, false, ErrTooLarge
	}

	_, more := forgehttp.NextPage(h)

	return body.Environments, more, nil
}

// Get looks up one environment by name.
func (c *Client) Get(ctx context.Context, r Ref) (Environment, error) {
	s, path, err := c.resolveRef(r)
	if err != nil {
		return Environment{}, err
	}

	return send(ctx, s, http.MethodGet, path, nil, r)
}

// Create creates an environment with default settings. It fails with
// ErrExists rather than changing an existing environment. GitHub's API
// creates or updates, so a concurrent create may still win the race.
func (c *Client) Create(ctx context.Context, r Ref) (Environment, error) {
	s, path, err := c.resolveRef(r)
	if err != nil {
		return Environment{}, err
	}

	_, err = send(ctx, s, http.MethodGet, path, nil, r)
	switch {
	case err == nil:
		return Environment{}, ErrExists
	case !errors.Is(err, ErrNotFound):
		return Environment{}, err
	}

	return send(ctx, s, http.MethodPut, path, struct{}{}, r)
}

// Delete deletes an environment. A missing environment is ErrNotFound.
func (c *Client) Delete(ctx context.Context, r Ref) error {
	s, path, err := c.resolveRef(r)
	if err != nil {
		return err
	}

	_, err = forgerest.Do(ctx, s.Session, http.MethodDelete, path, nil, nil)

	return upstream(err)
}

// Stop stops an environment natively. No implemented forge supports it, so
// valid requests fail with ErrUnsupported. It never stops rented compute.
func (c *Client) Stop(_ context.Context, r Ref) (Environment, error) {
	return Environment{}, c.unsupported(r)
}

// Restart restarts an environment natively. No implemented forge supports
// it, so valid requests fail with ErrUnsupported. It never touches rented
// compute.
func (c *Client) Restart(_ context.Context, r Ref) (Environment, error) {
	return Environment{}, c.unsupported(r)
}

// unsupported validates r, then reports ErrUnsupported.
func (c *Client) unsupported(r Ref) error {
	if _, _, err := c.resolveRef(r); err != nil {
		return err
	}

	return ErrUnsupported
}

// send makes one request for a single environment and decodes it.
func send(ctx context.Context, s Source, method, path string, body any, r Ref) (Environment, error) {
	var raw json.RawMessage
	if err := forgerest.Send(ctx, s.Session, method, path, body, &raw); err != nil {
		return Environment{}, upstream(err)
	}

	e, err := decode(raw, r.RepositoryRef)
	if err != nil {
		return Environment{}, err
	}
	if !strings.EqualFold(e.Name, r.Name) {
		return Environment{}, fmt.Errorf("native: mismatched environment name %q", e.Name)
	}

	return e, nil
}

// decode reads a GitHub environment.
func decode(raw json.RawMessage, r RepositoryRef) (Environment, error) {
	var v struct {
		ID        int64     `json:"id"`
		Name      string    `json:"name"`
		URL       string    `json:"html_url"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return Environment{}, fmt.Errorf("native: decode environment: %w", err)
	}
	if v.ID <= 0 || v.Name == "" {
		return Environment{}, errors.New("native: missing environment ID or name")
	}

	return Environment{
		Ref:       Ref{RepositoryRef: r, Name: v.Name},
		ID:        strconv.FormatInt(v.ID, 10),
		URL:       v.URL,
		CreatedAt: v.CreatedAt,
		UpdatedAt: v.UpdatedAt,
	}, nil
}

// upstream marks forge 404s with ErrNotFound and keeps the forge error.
func upstream(err error) error {
	if errors.Is(err, forgehttp.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}

	return err
}
