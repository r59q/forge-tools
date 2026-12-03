// Package web serves the standalone app and forwards its agent API calls.
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

// AgentProxy forwards the chat's forge-agents REST routes to a fixed upstream.
type AgentProxy struct {
	// Delegation configures optional setup and verified subscriber access before serving.
	Delegation Delegation
	target     *url.URL
	proxy      *httputil.ReverseProxy
	token      forgeauth.Credentials
	timeout    time.Duration
	stream     time.Duration
}

// NewAgentProxy configures forwarding with the server-side forge-agents token.
func NewAgentProxy(target *url.URL, token forgeauth.Credentials, timeout, stream time.Duration) *AgentProxy {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
		},
		FlushInterval:  -1,
		ModifyResponse: publicResponse,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "Forge agents unavailable", http.StatusBadGateway)
		},
	}
	return &AgentProxy{target: target, proxy: proxy, token: token, timeout: timeout, stream: stream}
}

func publicResponse(r *http.Response) error {
	if r.StatusCode >= 300 && r.StatusCode < 400 || r.StatusCode == http.StatusUnauthorized {
		return errors.New("unexpected forge-agents response")
	}
	contentType := r.Header.Get("Content-Type")
	r.Header = make(http.Header)
	r.Trailer = nil
	if r.StatusCode >= 400 {
		_ = r.Body.Close()
		r.Body = http.NoBody
		r.ContentLength = 0
		return nil
	}
	r.Header.Set("Content-Type", contentType)
	return nil
}

type access struct {
	setup, operator, needsSubscriber, stream bool
}

func (p *AgentProxy) serve(w http.ResponseWriter, r *http.Request, mode access) {
	id, request := r.PathValue("id"), r.PathValue("request")
	if (id != "" && !store.ValidID(id)) || (request != "" && !store.ValidID(request)) {
		http.NotFound(w, r)
		return
	}
	timeout := p.timeout
	if mode.stream {
		timeout = p.stream
		// The normal response deadline covers unary requests. A stream has
		// its own timeout and must flush incremental events until it ends.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + time.Second))
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	subject, valid := p.Delegation.subscriber(ctx, r.Header)
	if !valid || mode.needsSubscriber && subject == "" {
		http.Error(w, "Subscriber credential required", http.StatusForbidden)
		return
	}
	source := p.token
	if mode.operator || subject != "" {
		source = p.Delegation.Token
	}
	if source == nil {
		http.Error(w, "Forge agents unavailable", http.StatusServiceUnavailable)
		return
	}
	token, err := source.Token(ctx)
	if err != nil {
		http.Error(w, "Forge agents unavailable", http.StatusBadGateway)
		return
	}
	out := r.Clone(ctx)
	out.Header = make(http.Header)
	out.Trailer = nil
	for _, name := range []string{"Content-Type", "Accept"} {
		if value := r.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	if mode.operator {
		out.Header.Set(operatorHeader, "true")
	}
	if subject != "" {
		out.Header.Set(subscriberID, subject)
	}
	out.Header.Set("Authorization", "Bearer "+token)
	if mode.setup {
		p.forwardSetup(w, out)
		return
	}
	p.proxy.ServeHTTP(w, out)
}

func (p *AgentProxy) routes(mux *http.ServeMux, browserToken forgeauth.Credentials) {
	for _, pattern := range []string{
		"GET /v1/agents", "POST /v1/agents", "GET /v1/agents/{id}", "GET /v1/agents/{id}/events",
		"POST /v1/agents/{id}/messages", "POST /v1/agents/{id}/inputs/{request}", "POST /v1/agents/{id}/stop",
	} {
		mux.Handle(pattern, authorize(browserToken, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p.serve(w, r, access{})
		})))
	}
	mux.Handle("GET /v1/agents/{id}/stream", authorize(browserToken, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.serve(w, r, access{stream: true})
	})))
}
