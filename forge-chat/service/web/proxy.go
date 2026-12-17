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

// AgentProxy forwards the chat's forge-agents REST routes to the configured upstream or an addressed worker.
type AgentProxy struct {
	// Delegation configures optional setup and verified subscriber access before serving.
	Delegation Delegation
	// Dispatch binds worker requests to machine sessions. A nil dispatcher leaves workers offline.
	Dispatch MachineDispatch
	// CheckoutConnections returns the approved checkout connection IDs for a paired machine.
	CheckoutConnections func(ctx context.Context, id string) ([]string, error)
	target              *url.URL
	token               forgeauth.Credentials
	timeout             time.Duration
	stream              time.Duration
}

// NewAgentProxy configures forwarding with the server-side forge-agents token.
func NewAgentProxy(target *url.URL, token forgeauth.Credentials, timeout, stream time.Duration) *AgentProxy {
	return &AgentProxy{target: target, token: token, timeout: timeout, stream: stream}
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
	subject                                  string
	subjectVerified                          bool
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

	subject := mode.subject
	if !mode.subjectVerified {
		var valid bool
		subject, valid = p.Delegation.subscriber(ctx, r.Header)
		if !valid || mode.needsSubscriber && subject == "" {
			http.Error(w, "Subscriber credential required", http.StatusForbidden)
			return
		}
	}
	machine := r.PathValue("machine")
	checkoutSource := ""
	if !mode.setup {
		var status int
		var ok bool
		checkoutSource, status, ok = p.readCheckoutSource(r, machine)
		if !ok {
			http.Error(w, http.StatusText(status), status)
			return
		}
	}
	out := agentRequest(r.WithContext(ctx), mode.operator, subject)
	transport := p.transport(machine, mode.operator || subject != "")
	if mode.setup {
		forwardSetup(w, out, transport)
		return
	}
	modify := publicResponse
	if checkoutSource != "" {
		modify = func(resp *http.Response) error {
			return p.modifyAgentResponse(ctx, machine, checkoutSource, resp)
		}
	}
	forwardAgents(w, out, transport, modify)
}

func forwardAgents(w http.ResponseWriter, out *http.Request, transport http.RoundTripper, modify func(*http.Response) error) {
	proxy := httputil.ReverseProxy{
		// The transport owns addressing. agentRequest already selected the allowed headers.
		Rewrite:        func(*httputil.ProxyRequest) {},
		Transport:      transport,
		FlushInterval:  -1,
		ModifyResponse: modify,
		ErrorHandler:   dispatchError,
	}
	proxy.ServeHTTP(agentResponse{ResponseWriter: w, header: make(http.Header)}, out)
}

// ReverseProxy can relay informational headers and late trailers outside
// ModifyResponse. Commit only the final status and selected content type.
type agentResponse struct {
	http.ResponseWriter
	header http.Header
}

func (w agentResponse) Header() http.Header { return w.header }

func (w agentResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w agentResponse) WriteHeader(status int) {
	if status < 200 {
		return
	}
	if value := w.header.Get("Content-Type"); value != "" {
		w.ResponseWriter.Header().Set("Content-Type", value)
	}
	w.ResponseWriter.WriteHeader(status)
}

const streamPattern = "GET /v1/agents/{id}/stream"

func agentPatterns() []string {
	return []string{
		"GET /v1/agents", "POST /v1/agents", "GET /v1/agents/{id}", "GET /v1/agents/{id}/events",
		"POST /v1/agents/{id}/messages", "POST /v1/agents/{id}/inputs/{request}", "POST /v1/agents/{id}/stop",
		streamPattern,
	}
}

func (p *AgentProxy) routes(mux *http.ServeMux, browserToken forgeauth.Credentials) {
	for _, pattern := range agentPatterns() {
		stream := pattern == streamPattern
		agentRoute(mux, pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := p.Delegation.identify(r, browserToken)
			switch c.kind {
			case callerChat:
				p.serve(w, r, access{stream: stream})
			case callerGatewayAdmin, callerGatewayMember:
				p.serve(w, r, access{stream: stream, subject: c.userID, subjectVerified: true})
			default:
				http.Error(w, "Authentication required", http.StatusUnauthorized)
			}
		}))
	}
}
