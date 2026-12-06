// Package workerlink carries machine-addressed Agents requests over outbound WebSockets.
package workerlink

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"golang.org/x/net/http2"
	"golang.org/x/net/websocket"
)

const (
	protocol         = "forge-agents-h2-v1"
	handshakeTimeout = 10 * time.Second
	readIdle         = 25 * time.Second
)

// Gateway binds the machine registry's authenticated sessions to HTTP/2 clients.
type Gateway struct {
	registry *machines.Registry
	mu       sync.Mutex
	peers    map[string]*peer
}

type peer struct {
	lease  *machines.Connection
	client *http2.ClientConn
}

// NewGateway creates the dispatcher for one running Forge Chat service.
func NewGateway(registry *machines.Registry) *Gateway {
	return &Gateway{registry: registry, peers: make(map[string]*peer)}
}

// Routes adds the worker upgrade endpoint to the machine API.
func (g *Gateway) Routes(api http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/machines/{machine}/connect", g.upgrade)
	mux.Handle("/", api)
	return mux
}

func (g *Gateway) upgrade(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("machine")
	token, ok := forgeauth.AuthorizationToken(r.Header, "Bearer")
	if !ok || !machines.ValidID(id) || id == machines.DefaultID {
		http.Error(w, "Invalid machine credential", http.StatusUnauthorized)
		return
	}
	if err := g.registry.Verify(r.Context(), id, token); err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, machines.ErrCredential) {
			status = http.StatusUnauthorized
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	_, canUpgrade := w.(http.Hijacker)
	if !canUpgrade || r.Method != http.MethodGet || r.Header.Get("Sec-WebSocket-Protocol") != protocol {
		http.Error(w, "Worker upgrade required", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	server := websocket.Server{Handler: func(ws *websocket.Conn) {
		ws.PayloadType = websocket.BinaryFrame
		g.serve(ctx, id, token, ws)
	}}
	server.ServeHTTP(w, r)
}

// HTTP/2 closes its underlying connection when the read loop exits, even when idle.
type socket struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (s *socket) Close() error {
	s.once.Do(func() {
		close(s.done)
		_ = s.SetDeadline(time.Now())
		_ = s.Conn.Close()
	})
	return nil
}

func (g *Gateway) serve(ctx context.Context, id, token string, conn net.Conn) {
	s := &socket{Conn: conn, done: make(chan struct{})}
	defer func() { _ = s.Close() }()
	_ = s.SetDeadline(time.Now().Add(handshakeTimeout))
	transport := http2.Transport{ReadIdleTimeout: readIdle, PingTimeout: handshakeTimeout, WriteByteTimeout: handshakeTimeout}
	cc, err := transport.NewClientConn(s)
	if err != nil {
		return
	}
	defer func() { _ = cc.Close() }()
	// Publish only after the worker can answer HTTP/2 frames. A stalled upgrade
	// cannot displace an established worker.
	if err := cc.Ping(ctx); err != nil {
		return
	}
	_ = s.SetDeadline(time.Time{})
	p, err := g.attach(ctx, id, token, cc)
	if err != nil {
		return
	}
	defer g.detach(id, p)
	select {
	case <-p.lease.Done():
	case <-s.done:
	case <-ctx.Done():
	}
}

func (g *Gateway) attach(ctx context.Context, id, token string, cc *http2.ClientConn) (*peer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	lease, err := g.registry.Connect(ctx, id, token)
	if err != nil {
		return nil, err
	}
	p := &peer{lease: lease, client: cc}
	g.peers[id] = p
	return p, nil
}

func (g *Gateway) detach(id string, p *peer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p.lease.Close()
	if g.peers[id] == p {
		delete(g.peers, id)
	}
}

// Dispatch sends a request on the current session only. A lost call is never replayed.
func (g *Gateway) Dispatch(id string, r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	p := g.peers[id]
	g.mu.Unlock()
	if p == nil {
		return nil, web.ErrMachineOffline
	}
	select {
	case <-p.lease.Done():
		return nil, web.ErrMachineOffline
	default:
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host = "http", "agents"
	resp, err := p.client.RoundTrip(out)
	if err != nil && (p.client.State().Closed || p.client.State().Closing) {
		return nil, web.ErrMachineOffline
	}
	return resp, err
}
