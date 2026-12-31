package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

type checkoutManagement struct {
	base   *url.URL
	bearer forgeauth.Credentials
	http   http.Client
}

func openCheckoutManagement(base *url.URL, bearer forgeauth.Credentials) (*checkoutManagement, error) {
	if bearer == nil {
		return nil, errors.New("checkout management requires the operator bearer file")
	}
	return &checkoutManagement{
		base: base, bearer: bearer,
		http: http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (c *checkoutManagement) Provision(ctx context.Context, id string, connections []string) (string, string, error) {
	body, err := json.Marshal(map[string][]string{"connectionIds": connections})
	if err != nil {
		return "", "", machines.ErrCheckout
	}
	raw, err := c.call(ctx, http.MethodPut, id, body)
	if err != nil {
		return "", "", err
	}
	var grant struct {
		ProxyURL string `json:"proxyUrl"`
		Token    string `json:"token"`
	}
	if json.Unmarshal(raw, &grant) != nil {
		return "", "", machines.ErrCheckout
	}
	return grant.ProxyURL, grant.Token, nil
}

func (c *checkoutManagement) Withdraw(ctx context.Context, id string) error {
	_, err := c.call(ctx, http.MethodDelete, id, nil)
	return err
}

type repositoryListing struct {
	Configured   bool               `json:"configured"`
	Repositories []repositoryRecord `json:"repositories"`
}

type repositoryRecord struct {
	SourceID string `json:"sourceId"`
	Path     string `json:"path"`
}

// Repositories reads public repository identities from Management for chat creation.
func (c *checkoutManagement) Repositories(ctx context.Context) ([]byte, error) {
	const limit = 4 << 20
	target := c.base.JoinPath("v1", "repositories")
	data, err := c.request(ctx, http.MethodGet, target.String(), nil, limit)
	if err != nil {
		return nil, err
	}
	var listing repositoryListing
	if json.Unmarshal(data, &listing) != nil {
		return nil, machines.ErrCheckout
	}
	if listing.Repositories == nil {
		listing.Repositories = []repositoryRecord{}
	}
	return json.Marshal(listing)
}

func (c *checkoutManagement) call(ctx context.Context, method, id string, body []byte) ([]byte, error) {
	const limit = 8192
	target := c.base.JoinPath("v1", "machine-checkouts", url.PathEscape(id))
	return c.request(ctx, method, target.String(), body, limit)
}

func (c *checkoutManagement) request(ctx context.Context, method, target string, body []byte, limit int64) ([]byte, error) {
	var payload io.Reader
	if body != nil {
		payload = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, machines.ErrCheckout
	}
	token, err := c.bearer.Token(ctx)
	if err != nil {
		return nil, machines.ErrCheckout
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, machines.ErrCheckout
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode != http.StatusOK || err != nil || int64(len(data)) > limit {
		return nil, machines.ErrCheckout
	}
	return data, nil
}
