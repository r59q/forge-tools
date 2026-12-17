package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
)

const (
	checkoutNotConfiguredCode    = "checkout_not_configured"
	checkoutConnectionDeniedCode = "checkout_connection_denied"
)

func (p *AgentProxy) readCheckoutSource(r *http.Request, machine string) (string, int, bool) {
	if p.CheckoutConnections == nil || machine == "" || machine == machines.DefaultID ||
		r.Method != http.MethodPost || r.URL.Path != "/v1/agents" {
		return "", 0, true
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return "", http.StatusRequestEntityTooLarge, false
		}
		return "", http.StatusBadRequest, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	var create struct {
		Workspace struct {
			Kind       string `json:"kind"`
			Repository struct {
				Source string `json:"source"`
			} `json:"repository"`
		} `json:"workspace"`
	}
	if json.Unmarshal(body, &create) != nil || create.Workspace.Kind != "checkout" {
		return "", 0, true
	}
	return create.Workspace.Repository.Source, 0, true
}

func (p *AgentProxy) checkoutResponse(ctx context.Context, machine, source string) func(*http.Response) error {
	if source == "" || p.CheckoutConnections == nil {
		return publicResponse
	}
	return func(r *http.Response) error {
		if err := publicResponse(r); err != nil {
			return err
		}
		if r.StatusCode != http.StatusBadRequest && r.StatusCode != http.StatusNotFound {
			return nil
		}
		code := p.checkoutErrorCode(ctx, machine, source)
		if code == "" {
			return nil
		}
		payload := `{"code":"` + code + `"}`
		r.Header.Set("Content-Type", "application/json")
		r.Body = io.NopCloser(strings.NewReader(payload))
		r.ContentLength = int64(len(payload))
		return nil
	}
}

func (p *AgentProxy) checkoutErrorCode(ctx context.Context, machine, source string) string {
	allowed, err := p.CheckoutConnections(ctx, machine)
	if err != nil {
		return ""
	}
	if len(allowed) == 0 {
		return checkoutNotConfiguredCode
	}
	if !slices.Contains(allowed, source) {
		return checkoutConnectionDeniedCode
	}
	return ""
}
