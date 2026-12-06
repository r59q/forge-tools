package workerlink

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-chat/service/web"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const chatBearer = "synthetic-browser-credential"

type fixture struct {
	reg     *machines.Registry
	central *httptest.Server
	origin  *url.URL
}

func newFixture(t *testing.T, dir string) *fixture {
	t.Helper()
	reg, err := machines.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	g := NewGateway(reg)
	proxy := web.NewAgentProxy(nil, nil, time.Second*4, time.Second*5)
	proxy.Dispatch = g.Dispatch
	proxy.Delegation.Operator = forgeauth.StaticToken("operator-fixture")
	h := web.Handler(fstest.MapFS{}, g.Routes(http.NotFoundHandler()), proxy, forgeauth.StaticToken(chatBearer))
	mux := http.NewServeMux()
	mux.Handle(workerPrefix+"/", http.StripPrefix(workerPrefix, h))
	mux.Handle("/", h)
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	return &fixture{reg, s, u}
}

func (f *fixture) identity(t *testing.T) *pb.ExchangeMachineEnrollmentResponse {
	t.Helper()
	e, err := f.reg.Create(t.Context(), "Builder")
	if err != nil {
		t.Fatal(err)
	}
	i, err := f.reg.Exchange(t.Context(), e.EnrollmentCode)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func (f *fixture) state(t *testing.T, id, want string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		list, err := f.reg.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			if m.MachineId == id && m.State == want {
				return
			}
		}
		time.Sleep(time.Millisecond * 5)
	}
	t.Fatalf("machine did not become %s", want)
}

type testWorker struct {
	stop          context.CancelFunc
	done          chan struct{}
	streamStopped chan struct{}
	nextRecord    chan struct{}
}

func (f *fixture) start(t *testing.T, identity *pb.ExchangeMachineEnrollmentResponse, label string) *testWorker {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	worker := &testWorker{stop: stop, done: make(chan struct{}), streamStopped: make(chan struct{}, 2), nextRecord: make(chan struct{})}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Bearer local-" + label
		if r.Header.Get("X-Forge-Operator") == "true" {
			want += "-delegation"
		}
		if r.Header.Get("Authorization") != want || r.Header.Get("Cookie") != "" || r.Header.Get("X-Forge-Subscriber-Token") != "" {
			t.Error("worker sent unexpected authority to local Agents")
		}
		if r.URL.Path == "/v1/clients" {
			_, _ = io.WriteString(w, `{"clients":[{"client":"codex","source":"saved","state":"ready"}],"secret":"private"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Private", "fixture-secret")
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Trailer", "X-Private-Trailer")
		defer w.Header().Set("X-Private-Trailer", "fixture-secret")
		_, _ = fmt.Fprintf(w, "%s %s %s\n", label, r.URL.RequestURI(), body)
		if strings.HasSuffix(r.URL.Path, "/stream") {
			_ = http.NewResponseController(w).Flush()
			select {
			case <-worker.nextRecord:
				_, _ = fmt.Fprintln(w, label+" next")
				_ = http.NewResponseController(w).Flush()
			case <-r.Context().Done():
			}
			<-r.Context().Done()
			worker.streamStopped <- struct{}{}
		}
	}))
	t.Cleanup(local.Close)
	target, _ := url.Parse(local.URL)
	handler := web.LocalAgents(target, forgeauth.StaticToken("local-"+label), forgeauth.StaticToken("local-"+label+"-delegation"))
	go func() {
		defer close(worker.done)
		_ = Connect(ctx, f.origin, identity.MachineId, identity.MachineToken, handler)
	}()
	t.Cleanup(func() { stop(); await(t, worker.done) })
	f.state(t, identity.MachineId, "connected")
	return worker
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second * 4):
		t.Fatal("connection or stream stayed open")
	}
}

func (f *fixture) request(t *testing.T, ctx context.Context, id, method, path, body, token string) *http.Response {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, method, f.central.URL+"/v1/chat-machines/"+id+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Cookie", "private")
	trace := &httptrace.ClientTrace{Got1xxResponse: func(_ int, h textproto.MIMEHeader) error {
		if h.Get("X-Private") != "" {
			t.Error("worker disclosed private informational headers")
		}
		return nil
	}}
	resp, err := f.central.Client().Do(r.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("X-Private") != "" {
		t.Fatal("worker header escaped")
	}
	return resp
}

func reply(t *testing.T, resp *http.Response, status int) string {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if len(resp.Trailer) != 0 {
		t.Fatal("worker disclosed private trailers")
	}
	if err != nil || resp.StatusCode != status {
		t.Fatalf("expected %d, received %d, read error %v", status, resp.StatusCode, err)
	}
	return string(body)
}

func (f *fixture) message(t *testing.T, id, label string) {
	t.Helper()
	resp := f.request(t, t.Context(), id, "POST", "/agents/same/messages", "hello", chatBearer)
	defer func() { _ = resp.Body.Close() }()
	if got := reply(t, resp, 200); got != label+" /v1/agents/same/messages hello\n" {
		t.Fatal("message routed to wrong worker")
	}
}

func (f *fixture) stream(t *testing.T, ctx context.Context, id, label string) *bufio.Reader {
	t.Helper()
	resp := f.request(t, ctx, id, "GET", "/agents/same/stream?after=4", "", chatBearer)
	t.Cleanup(func() { _ = resp.Body.Close() })
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if resp.StatusCode != 200 || err != nil || first != label+" /v1/agents/same/stream?after=4 \n" {
		t.Fatal("first record did not arrive")
	}
	return reader
}

func TestTwoOutboundWorkers(t *testing.T) {
	f := newFixture(t, t.TempDir())
	a, b := f.identity(t), f.identity(t)
	one := f.start(t, a, "one")
	two := f.start(t, b, "two")
	stream := f.stream(t, t.Context(), a.MachineId, "one")
	f.message(t, a.MachineId, "one")
	f.message(t, b.MachineId, "two")
	resp := f.request(t, t.Context(), b.MachineId, "GET", "/clients", "", "operator-fixture")
	defer func(body io.Closer) { _ = body.Close() }(resp.Body)
	if got := reply(t, resp, 200); !strings.Contains(got, "codex") || strings.Contains(got, "secret") {
		t.Fatal("invalid projected setup response")
	}
	close(one.nextRecord)
	if line, err := stream.ReadString('\n'); err != nil || line != "one next\n" {
		t.Fatal("second record did not arrive on the open stream")
	}
	one.stop()
	await(t, one.done)
	if _, err := io.ReadAll(stream); err == nil {
		t.Fatal("dropped stream reported success")
	}
	f.state(t, a.MachineId, "offline")
	resp = f.request(t, t.Context(), a.MachineId, "GET", "/agents", "", chatBearer)
	defer func() { _ = resp.Body.Close() }()
	if reply(t, resp, 503) != `{"code":"machine_offline"}` {
		t.Fatal("unclear offline response")
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.stream(t, ctx, b.MachineId, "two")
	cancel()
	await(t, two.streamStopped)
	f.message(t, b.MachineId, "two")
}

func TestReplacementRevocationAndRestart(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, dir)
	id := f.identity(t)
	first := f.start(t, id, "first")
	oldStream := f.stream(t, t.Context(), id.MachineId, "first")
	f.start(t, id, "replacement")
	await(t, first.done)
	await(t, first.streamStopped)
	if _, err := io.ReadAll(oldStream); err == nil {
		t.Fatal("replacement did not interrupt the old stream")
	}
	f.message(t, id.MachineId, "replacement")
	if err := f.reg.Close(); err != nil {
		t.Fatal(err)
	}
	f.central.Close()
	f = newFixture(t, dir)
	f.state(t, id.MachineId, "offline")
	active := f.start(t, id, "reconnected")
	f.message(t, id.MachineId, "reconnected")
	revokedStream := f.stream(t, t.Context(), id.MachineId, "reconnected")
	if err := f.reg.Revoke(t.Context(), id.MachineId); err != nil {
		t.Fatal(err)
	}
	await(t, active.done)
	await(t, active.streamStopped)
	if _, err := io.ReadAll(revokedStream); err == nil {
		t.Fatal("revocation did not interrupt the stream")
	}
	f.state(t, id.MachineId, "revoked")
	err := Connect(t.Context(), f.origin, id.MachineId, id.MachineToken, http.NotFoundHandler())
	if err == nil || strings.Contains(err.Error(), id.MachineToken) {
		t.Fatal("revoked credential accepted or disclosed")
	}
}

func TestWrongMachineCredentialCannotReplacePeer(t *testing.T) {
	f := newFixture(t, t.TempDir())
	a, b := f.identity(t), f.identity(t)
	f.start(t, a, "original")
	err := Connect(t.Context(), f.origin, a.MachineId, b.MachineToken, http.NotFoundHandler())
	if err == nil || strings.Contains(err.Error(), b.MachineToken) {
		t.Fatal("foreign credential accepted or disclosed")
	}
	f.message(t, a.MachineId, "original")
	f.state(t, b.MachineId, "offline")
}
