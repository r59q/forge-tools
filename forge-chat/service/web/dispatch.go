package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
)

// ErrMachineOffline means the addressed worker has no live session.
var ErrMachineOffline = errors.New("machine offline")

// MachineDispatch sends an Agents request over the authenticated session for id.
// Requests carry a relative URL and verified assertions. Implementations must
// honor request cancellation and return ErrMachineOffline if the session is absent.
type MachineDispatch func(id string, request *http.Request) (*http.Response, error)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (p *AgentProxy) transport(machine string, delegated bool) roundTripFunc {
	if machine != "" && machine != machines.DefaultID {
		return func(r *http.Request) (*http.Response, error) {
			if p.Dispatch == nil {
				return nil, ErrMachineOffline
			}
			return p.Dispatch(machine, r)
		}
	}
	return func(r *http.Request) (*http.Response, error) {
		if p.DefaultEnabled != nil {
			enabled, err := p.DefaultEnabled(r.Context())
			if err != nil || !enabled {
				return nil, ErrMachineOffline
			}
		}
		source := p.token
		if delegated {
			source = p.Delegation.Token
		}
		if source == nil {
			return nil, errNoAuthority
		}
		token, err := source.Token(r.Context())
		if err != nil {
			return nil, err
		}
		upstream := httputil.ProxyRequest{Out: r}
		upstream.SetURL(p.target)
		r.Header.Set("Authorization", "Bearer "+token)
		return http.DefaultTransport.RoundTrip(r)
	}
}

var errNoAuthority = errors.New("upstream authority unavailable")

func dispatchError(w http.ResponseWriter, _ *http.Request, err error) {
	switch {
	case errors.Is(err, ErrMachineOffline):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"code":"machine_offline"}`)
	case errors.Is(err, errNoAuthority):
		http.Error(w, "Forge agents unavailable", http.StatusServiceUnavailable)
	default:
		http.Error(w, "Forge agents unavailable", http.StatusBadGateway)
	}
}

// Build the worker envelope from the minimum browser input. In particular,
// keep the public host, bearer, proof, trailers and forwarded headers local.
func agentRequest(r *http.Request, operator bool, subject string) *http.Request {
	out := &http.Request{
		Method: r.Method, URL: &url.URL{Path: r.URL.Path, RawQuery: r.URL.RawQuery},
		Header: make(http.Header), Body: r.Body, ContentLength: r.ContentLength,
	}
	for _, name := range []string{"Content-Type", "Accept"} {
		if value := r.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	if operator {
		out.Header.Set(operatorHeader, "true")
	}
	if subject != "" {
		out.Header.Set(subscriberID, subject)
	}
	return out.WithContext(r.Context())
}
