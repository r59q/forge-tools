package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	"github.com/r59q/forge-tools/forge-connector/library/proxy"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth/github"
	"github.com/r59q/forge-tools/forge-environments/library/daytona"
	pb "github.com/r59q/forge-tools/forge-environments/service/environmentspb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	testServiceToken   = "synthetic-service-token"
	testConnectorToken = "synthetic-connector-token"
	testForgeSecret    = "synthetic-forge-secret"
	testDaytonaKey     = "dtn_synthetic_key_0123456789"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{now: start.UTC()}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeSandbox struct {
	daytona.Sandbox
	sessions map[string]bool
	files    map[string][]byte
}

type fakeDaytona struct {
	t      *testing.T
	server *httptest.Server
	apiKey string

	mu            sync.Mutex
	seq           int
	previewSeq    int
	sandboxes     map[string]*fakeSandbox
	creates       []daytona.SandboxRequest
	headers       []http.Header
	deletedIDs    []string
	expiredTokens []string
	onDelete      func(ctx context.Context, id string) error
}

func newFakeDaytona(t *testing.T, apiKey string) *fakeDaytona {
	t.Helper()
	f := &fakeDaytona{
		t:         t,
		apiKey:    apiKey,
		sandboxes: map[string]*fakeSandbox{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeDaytona) apiURL() string {
	return f.server.URL + "/api"
}

func (f *fakeDaytona) setOnDelete(fn func(ctx context.Context, id string) error) {
	f.mu.Lock()
	f.onDelete = fn
	f.mu.Unlock()
}

func (f *fakeDaytona) createRequests() []daytona.SandboxRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]daytona.SandboxRequest(nil), f.creates...)
}

func (f *fakeDaytona) requestHeaders() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers...)
}

func (f *fakeDaytona) deleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletedIDs...)
}

func (f *fakeDaytona) revokedDemos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.expiredTokens...)
}

func (f *fakeDaytona) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.headers = append(f.headers, r.Header.Clone())
	f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer "+f.apiKey {
		writeFakeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	path := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(path, "/")

	switch {
	case r.Method == http.MethodPost && path == "api/sandbox":
		f.handleCreate(w, r)
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "api" && parts[1] == "sandbox":
		f.handleGet(w, parts[2])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "api" && parts[1] == "sandbox" && parts[3] == "stop":
		f.handleStop(w, parts[2])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "api" && parts[1] == "sandbox" && parts[3] == "start":
		f.handleStart(w, parts[2])
	case r.Method == http.MethodDelete && len(parts) == 3 && parts[0] == "api" && parts[1] == "sandbox":
		f.handleDelete(w, r, parts[2])
	case r.Method == http.MethodGet && len(parts) == 6 && parts[0] == "api" && parts[1] == "sandbox" &&
		parts[3] == "ports" && parts[5] == "signed-preview-url":
		f.handleSignedPreview(w, r, parts[2], parts[4])
	case r.Method == http.MethodPost && len(parts) == 8 && parts[0] == "api" && parts[1] == "sandbox" &&
		parts[3] == "ports" && parts[5] == "signed-preview-url" && parts[7] == "expire":
		f.handleExpirePreview(w, parts[6])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "toolbox" && parts[2] == "files" && parts[3] == "upload":
		f.handleUploadFile(w, r, parts[1])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "toolbox" && parts[2] == "process" && parts[3] == "session":
		f.handleCreateSession(w, r, parts[1])
	case r.Method == http.MethodPost && len(parts) == 6 && parts[0] == "toolbox" && parts[2] == "process" &&
		parts[3] == "session" && parts[5] == "exec":
		f.handleExecSession(w, r, parts[1], parts[4])
	case r.Method == http.MethodDelete && len(parts) == 5 && parts[0] == "toolbox" && parts[2] == "process" && parts[3] == "session":
		f.handleDeleteSession(w, parts[1], parts[4])
	default:
		writeFakeError(w, http.StatusNotFound, "unknown route "+r.Method+" "+r.URL.Path)
	}
}

func (f *fakeDaytona) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req daytona.SandboxRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeFakeError(w, http.StatusBadRequest, "bad create body")
		return
	}

	f.mu.Lock()
	f.seq++
	f.creates = append(f.creates, req)
	sb := &fakeSandbox{
		Sandbox: daytona.Sandbox{
			ID:              fmt.Sprintf("sb-%d", f.seq),
			Name:            req.Name,
			State:           daytona.StateStarted,
			Target:          req.Target,
			Class:           "container",
			ToolboxProxyURL: f.server.URL + "/toolbox",
		},
		sessions: map[string]bool{},
		files:    map[string][]byte{},
	}
	f.sandboxes[sb.ID] = sb
	f.mu.Unlock()

	writeFakeJSON(w, sb.Sandbox)
}

func (f *fakeDaytona) lookupLocked(handle string) *fakeSandbox {
	if sb, ok := f.sandboxes[handle]; ok {
		return sb
	}
	for _, sb := range f.sandboxes {
		if sb.Name == handle && sb.State != daytona.StateDestroyed {
			return sb
		}
	}
	return nil
}

func (f *fakeDaytona) handleGet(w http.ResponseWriter, handle string) {
	f.mu.Lock()
	sb := f.lookupLocked(handle)
	if sb == nil || sb.State == daytona.StateDestroyed {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	out := sb.Sandbox
	f.mu.Unlock()
	writeFakeJSON(w, out)
}

func (f *fakeDaytona) handleStop(w http.ResponseWriter, handle string) {
	f.mu.Lock()
	sb := f.lookupLocked(handle)
	if sb == nil || sb.State == daytona.StateDestroyed {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sb.State = daytona.StateStopped
	out := sb.Sandbox
	f.mu.Unlock()
	writeFakeJSON(w, out)
}

func (f *fakeDaytona) handleStart(w http.ResponseWriter, handle string) {
	f.mu.Lock()
	sb := f.lookupLocked(handle)
	if sb == nil || sb.State == daytona.StateDestroyed {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sb.State = daytona.StateStarted
	out := sb.Sandbox
	f.mu.Unlock()
	writeFakeJSON(w, out)
}

func (f *fakeDaytona) handleDelete(w http.ResponseWriter, r *http.Request, handle string) {
	f.mu.Lock()
	hook := f.onDelete
	f.mu.Unlock()

	if hook != nil {
		if err := hook(r.Context(), handle); err != nil {
			writeFakeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
	}

	f.mu.Lock()
	sb := f.lookupLocked(handle)
	if sb == nil || sb.State == daytona.StateDestroyed {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sb.State = daytona.StateDestroyed
	f.deletedIDs = append(f.deletedIDs, sb.ID)
	out := sb.Sandbox
	f.mu.Unlock()
	writeFakeJSON(w, out)
}

func (f *fakeDaytona) handleSignedPreview(w http.ResponseWriter, _ *http.Request, handle, portRaw string) {
	port, err := strconv.Atoi(portRaw)
	if err != nil {
		writeFakeError(w, http.StatusBadRequest, "bad port")
		return
	}

	f.mu.Lock()
	sb := f.lookupLocked(handle)
	if sb == nil || sb.State != daytona.StateStarted {
		f.mu.Unlock()
		writeFakeError(w, http.StatusBadRequest, "sandbox unavailable")
		return
	}
	f.previewSeq++
	tok := fmt.Sprintf("preview-tok-%d", f.previewSeq)
	resp := daytona.SignedPreviewURL{
		SandboxID: sb.ID,
		Port:      port,
		Token:     tok,
		URL:       fmt.Sprintf("%s/preview/%s/%d/%s", f.server.URL, sb.ID, port, tok),
	}
	f.mu.Unlock()
	writeFakeJSON(w, resp)
}

func (f *fakeDaytona) handleExpirePreview(w http.ResponseWriter, tok string) {
	f.mu.Lock()
	f.expiredTokens = append(f.expiredTokens, tok)
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeDaytona) uploadedFiles(sbID string) map[string][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	sb, ok := f.sandboxes[sbID]
	if !ok {
		return nil
	}
	out := make(map[string][]byte, len(sb.files))
	for k, v := range sb.files {
		out[k] = append([]byte(nil), v...)
	}
	return out
}

func (f *fakeDaytona) handleUploadFile(w http.ResponseWriter, r *http.Request, sbID string) {
	dest := r.URL.Query().Get("path")
	if dest == "" {
		writeFakeError(w, http.StatusBadRequest, "missing path")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeFakeError(w, http.StatusBadRequest, "missing file")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		writeFakeError(w, http.StatusBadRequest, "read file")
		return
	}
	f.mu.Lock()
	sb, ok := f.sandboxes[sbID]
	if !ok || sb.State != daytona.StateStarted {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "sandbox unavailable")
		return
	}
	sb.files[dest] = data
	f.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (f *fakeDaytona) handleCreateSession(w http.ResponseWriter, r *http.Request, sbID string) {
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SessionID == "" {
		writeFakeError(w, http.StatusBadRequest, "bad session")
		return
	}
	f.mu.Lock()
	sb, ok := f.sandboxes[sbID]
	if !ok || sb.State != daytona.StateStarted {
		f.mu.Unlock()
		writeFakeError(w, http.StatusNotFound, "sandbox unavailable")
		return
	}
	sb.sessions[body.SessionID] = true
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
}

func (f *fakeDaytona) handleExecSession(w http.ResponseWriter, r *http.Request, sbID, sid string) {
	var req daytona.SessionExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeFakeError(w, http.StatusBadRequest, "bad exec")
		return
	}
	f.mu.Lock()
	sb, ok := f.sandboxes[sbID]
	hasSess := ok && sb.sessions[sid]
	f.mu.Unlock()
	if !hasSess {
		writeFakeError(w, http.StatusNotFound, "session not found")
		return
	}

	if req.RunAsync {
		writeFakeJSON(w, daytona.SessionExecuteResponse{
			CmdID: "bg-cmd-1",
		})
		return
	}

	exit := 0
	writeFakeJSON(w, daytona.SessionExecuteResponse{
		CmdID:    "cmd-1",
		ExitCode: &exit,
		Stdout:   "ran:" + req.Command,
	})
}

func (f *fakeDaytona) handleDeleteSession(w http.ResponseWriter, sbID, sid string) {
	f.mu.Lock()
	if sb, ok := f.sandboxes[sbID]; ok {
		delete(sb.sessions, sid)
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func writeFakeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeFakeError(w http.ResponseWriter, statusCode int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]any{"statusCode": statusCode, "message": msg})
}

type connectorBrokerStub struct {
	forgeURL string
	revoked  atomic.Bool
}

func (b *connectorBrokerStub) Connection(_ context.Context, id broker.ID) (forgeauth.Connection, error) {
	if id != "gh" {
		return forgeauth.Connection{}, broker.ErrNotFound
	}
	return forgeauth.Connection{Kind: forgeauth.GitHub, BaseURL: b.forgeURL}, nil
}

func (b *connectorBrokerStub) VerifyClient(_ context.Context, token forgeauth.StaticToken, _ broker.ID) (broker.Client, error) {
	if token != testConnectorToken || b.revoked.Load() {
		return broker.Client{}, broker.ErrUnauthorized
	}
	return broker.Client{}, nil
}

func (b *connectorBrokerStub) IssueToken(_ context.Context, id broker.ID) (broker.IssuedToken, error) {
	if id != "gh" {
		return broker.IssuedToken{}, broker.ErrNotFound
	}
	return broker.IssuedToken{
		Kind:    forgeauth.GitHub,
		BaseURL: b.forgeURL,
		Token:   testForgeSecret,
	}, nil
}

func (b *connectorBrokerStub) ClientConnections(_ context.Context, token forgeauth.StaticToken) ([]broker.ClientConnection, error) {
	if token != testConnectorToken || b.revoked.Load() {
		return nil, broker.ErrUnauthorized
	}
	return []broker.ClientConnection{{
		ID:     "gh",
		Kind:   forgeauth.GitHub,
		Status: broker.StatusOK,
	}}, nil
}

type fakeGitHubEnvServer struct {
	mu      sync.Mutex
	envs    map[string]string
	authHdr []string
}

func newFakeConnectorWithGitHub(t *testing.T) (string, *connectorBrokerStub, *fakeGitHubEnvServer) {
	t.Helper()
	gh := &fakeGitHubEnvServer{envs: map[string]string{}}
	forgeSrv := httptest.NewServer(http.HandlerFunc(gh.serve))
	t.Cleanup(forgeSrv.Close)

	stub := &connectorBrokerStub{forgeURL: forgeSrv.URL}
	reg := &forgeauth.Registry{}
	if err := reg.Register(github.Provider{}); err != nil {
		t.Fatal(err)
	}
	h, err := proxy.New(proxy.Config{
		Verifier:    stub,
		TokenIssuer: stub,
		Connections: stub,
		Registry:    reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxySrv := httptest.NewServer(h)
	t.Cleanup(proxySrv.Close)
	return proxySrv.URL, stub, gh
}

func (g *fakeGitHubEnvServer) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.authHdr = append(g.authHdr, r.Header.Get("Authorization"))

	if r.Header.Get("Authorization") != "Bearer "+testForgeSecret {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	listPath := "/repos/acme/app/environments"
	path := r.URL.EscapedPath()
	if path == listPath && r.Method == http.MethodGet {
		items := make([]map[string]any, 0, len(g.envs))
		id := 0
		for _, name := range g.envs {
			id++
			items = append(items, map[string]any{
				"id":       id,
				"name":     name,
				"html_url": "https://github.com/acme/app/deployments?env=" + url.QueryEscape(name),
			})
		}
		writeFakeJSON(w, map[string]any{"environments": items})
		return
	}

	prefix := listPath + "/"
	if !strings.HasPrefix(path, prefix) {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	name, err := url.PathUnescape(strings.TrimPrefix(path, prefix))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := strings.ToLower(name)
	_, exists := g.envs[key]

	switch {
	case r.Method == http.MethodPut:
		g.envs[key] = name
		writeFakeJSON(w, map[string]any{
			"id":       1,
			"name":     name,
			"html_url": "https://github.com/acme/app/deployments?env=" + url.QueryEscape(name),
		})
	case !exists:
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet:
		writeFakeJSON(w, map[string]any{
			"id":       1,
			"name":     g.envs[key],
			"html_url": "https://github.com/acme/app/deployments?env=" + url.QueryEscape(g.envs[key]),
		})
	case r.Method == http.MethodDelete:
		delete(g.envs, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type runningService struct {
	httpBase   string
	grpcClient pb.EnvironmentsServiceClient
	stop       func()
}

func startService(t *testing.T, s settings, opt runtimeOptions) *runningService {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	type addrs struct {
		grpc, http net.Addr
	}
	ready := make(chan addrs, 1)
	done := make(chan error, 1)

	opt.ready = func(g, h net.Addr) {
		ready <- addrs{grpc: g, http: h}
	}

	go func() {
		done <- runWith(ctx, s, opt)
	}()

	var bound addrs
	select {
	case bound = <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("service exited before ready: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("service startup timed out")
	}

	conn, err := grpc.NewClient(
		bound.grpc.String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		cancel()
		if runErr := <-done; runErr != nil {
			t.Errorf("service shutdown error: %v", runErr)
		}
		t.Fatal(err)
	}

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			_ = conn.Close()
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("service shutdown error: %v", err)
				}
			case <-time.After(7 * time.Second):
				t.Error("service shutdown timed out")
			}
		})
	}
	t.Cleanup(stop)

	return &runningService{
		httpBase:   "http://" + bound.http.String(),
		grpcClient: pb.NewEnvironmentsServiceClient(conn),
		stop:       stop,
	}
}

func authedGRPC() context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testServiceToken)
}

func restDo(t *testing.T, method, target, token string, in proto.Message) (int, []byte) {
	t.Helper()
	var body io.Reader
	if in != nil {
		data, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func restExpect(t *testing.T, method, target string, in, out proto.Message) {
	t.Helper()
	code, raw := restDo(t, method, target, testServiceToken, in)
	if code != http.StatusOK {
		t.Fatalf("%s %s: status %d body %s", method, target, code, raw)
	}
	if out != nil {
		if err := protojson.Unmarshal(raw, out); err != nil {
			t.Fatalf("unmarshal %s %s (%q): %v", method, target, raw, err)
		}
	}
}
