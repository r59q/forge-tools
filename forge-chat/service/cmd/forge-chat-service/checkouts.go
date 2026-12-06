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

func (c *checkoutManagement) call(ctx context.Context, method, id string, body []byte) ([]byte, error) {
	target := c.base.JoinPath("v1", "machine-checkouts", id)
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, machines.ErrCheckout
	}
	token, err := c.bearer.Token(ctx)
	if err != nil {
		return nil, machines.ErrCheckout
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, machines.ErrCheckout
	}
	defer func() { _ = resp.Body.Close() }()
	const limit = 8192
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode != http.StatusOK || err != nil || len(data) > limit {
		return nil, machines.ErrCheckout
	}
	return data, nil
}
