package daytona

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Synthetic test values only. No real Daytona account is used.
const (
	testKey     = "dtn_synthetic-test-key-0123456789"
	testOrg     = "org-synthetic"
	envCanary   = "env-canary-value"
	testToolbox = "/toolbox"
)

type fakeSession struct {
	id       string
	running  bool
	commands []SessionExecuteRequest
}

type fakeExecRecord struct {
	sandboxID string
	sessionID string
	req       SessionExecuteRequest
	raw       string
}

type fakeUploadRecord struct {
	sandboxID string
	path      string
	content   []byte
}

type fakePreviewRequest struct {
	sandboxID        string
	port             int
	expiresInSeconds int
}

type fakePreviewToken struct {
	sandboxID string
	port      int
	token     string
	expiresAt time.Time
	revoked   bool
}

// fakeSandbox is one simulated sandbox. pending counts the GETs before
// state becomes next, to simulate delayed readiness.
type fakeSandbox struct {
	Sandbox
	desired  string
	next     string
	pending  int
	labels   map[string]string
	files    map[string][]byte
	sessions map[string]*fakeSession
	services map[int]string
}

// fakeDaytona simulates the Daytona sandbox API without network rentals.
type fakeDaytona struct {
	t      *testing.T
	server *httptest.Server

	mu                 sync.Mutex
	nowFn              func() time.Time
	seq                int
	cmdSeq             int
	previewSeq         int
	delay              int
	sandboxes          map[string]*fakeSandbox
	previews           map[string]*fakePreviewToken
	calls              []string
	failNext           map[string]int
	creates            []SandboxRequest
	headers            []http.Header
	holdCreate         bool
	createFails        string
	createReason       string
	createRaw          []string
	uploads            []fakeUploadRecord
	execs              []fakeExecRecord
	deletedSessions    []string
	previewRequests    []fakePreviewRequest
	expiredTokens      []string
	rawExecResponse    string
	rawPreviewResponse string
	onExec             func(ctx context.Context, sbID, sessionID string, req SessionExecuteRequest) (SessionExecuteResponse, int, string)
	onExpirePreview    func(sbID string, port int, token string) (int, string)
}

func newFakeDaytona(t *testing.T) *fakeDaytona {
	t.Helper()

	f := &fakeDaytona{
		t:         t,
		nowFn:     func() time.Time { return time.Now().UTC() },
		sandboxes: map[string]*fakeSandbox{},
		previews:  map[string]*fakePreviewToken{},
		failNext:  map[string]int{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeDaytona) config() Config {
	return Config{
		APIKey:         testKey,
		APIURL:         f.server.URL + "/api",
		OrganizationID: testOrg,
		Snapshot:       "default-snapshot",
		Target:         "us",
		PollInterval:   time.Millisecond,
		ReadyTimeout:   2 * time.Second,
	}
}

func (f *fakeDaytona) provider() *Provider {
	f.t.Helper()

	p, err := New(f.config())
	if err != nil {
		f.t.Fatal(err)
	}

	return p
}

// setDelay makes later transitions take n extra GET polls.
func (f *fakeDaytona) setDelay(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = n
}

// fail makes the next request matching route return status.
func (f *fakeDaytona) fail(route string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext[route] = status
}

func (f *fakeDaytona) set(id string, change func(*fakeSandbox)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f.sandboxes[id])
}

func (f *fakeDaytona) state(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[id]
	if !ok {
		return ""
	}

	return sb.State
}

func (f *fakeDaytona) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeDaytona) createBodies() []SandboxRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SandboxRequest(nil), f.creates...)
}

func (f *fakeDaytona) rawCreates() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.createRaw...)
}

func (f *fakeDaytona) requestHeaders() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers...)
}

func (f *fakeDaytona) uploadLog() []fakeUploadRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeUploadRecord(nil), f.uploads...)
}

func (f *fakeDaytona) execLog() []fakeExecRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeExecRecord(nil), f.execs...)
}

func (f *fakeDaytona) deletedSessionLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletedSessions...)
}

func (f *fakeDaytona) sandboxFiles(id string) map[string][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[id]
	if !ok {
		return nil
	}

	out := make(map[string][]byte, len(sb.files))
	for k, v := range sb.files {
		out[k] = append([]byte(nil), v...)
	}

	return out
}

func (f *fakeDaytona) sessionRunning(sbID, sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[sbID]
	if !ok {
		return false
	}

	sess, ok := sb.sessions[sessionID]
	return ok && sess.running
}

func (f *fakeDaytona) activeSessionCount(sbID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb, ok := f.sandboxes[sbID]
	if !ok {
		return 0
	}

	return len(sb.sessions)
}

// update changes fake settings under the lock.
func (f *fakeDaytona) update(change func(*fakeDaytona)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeDaytona) setClock(fn func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nowFn = fn
}

func (f *fakeDaytona) now() time.Time {
	return f.nowFn().UTC()
}

// listenService registers a fake already-running HTTP service on port inside sbID.
func (f *fakeDaytona) listenService(sbID string, port int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sb, ok := f.sandboxes[sbID]; ok {
		sb.services[port] = body
	}
}

func (f *fakeDaytona) previewRequestLog() []fakePreviewRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakePreviewRequest(nil), f.previewRequests...)
}

func (f *fakeDaytona) expiredTokenLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.expiredTokens...)
}

func (f *fakeDaytona) activePreviewCount(sbID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	now := f.now()
	count := 0
	for _, tok := range f.previews {
		if tok.sandboxID == sbID && !tok.revoked && now.Before(tok.expiresAt) {
			count++
		}
	}

	return count
}

func (f *fakeDaytona) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/preview/") {
		f.servePreview(w, r)
		return
	}

	route := r.Method + " " + routePattern(r.URL.Path)

	f.mu.Lock()
	f.calls = append(f.calls, route)
	f.headers = append(f.headers, r.Header.Clone())
	status, failing := f.failNext[route]
	delete(f.failNext, route)
	hold := f.holdCreate
	f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer "+testKey {
		writeError(w, http.StatusUnauthorized, "bad key")
		return
	}
	if failing {
		writeError(w, status, "injected failure for "+route)
		return
	}
	// holdCreate creates the sandbox but never answers, like a lost response.
	if hold && route == "POST /api/sandbox" {
		f.create(httptest.NewRecorder(), r)
		<-r.Context().Done()
		return
	}

	f.route(w, r, route)
}

func (f *fakeDaytona) route(w http.ResponseWriter, r *http.Request, route string) {
	switch route {
	case "POST /api/sandbox":
		f.create(w, r)
	case "GET /api/sandbox/{h}":
		f.get(w, r)
	case "POST /api/sandbox/{h}/start":
		f.transition(w, r, f.start)
	case "POST /api/sandbox/{h}/stop":
		f.transition(w, r, f.stop)
	case "DELETE /api/sandbox/{h}":
		f.transition(w, r, f.destroy)
	case "GET /api/sandbox/{h}/ports/{port}/preview-url":
		f.previewURL(w, r)
	case "GET /api/sandbox/{h}/ports/{port}/signed-preview-url":
		f.signedPreviewURL(w, r)
	case "POST /api/sandbox/{h}/ports/{port}/signed-preview-url/{token}/expire":
		f.expireSignedPreviewURL(w, r)
	case "POST /toolbox/{h}/process/execute":
		writeJSON(w, map[string]any{"exitCode": 0, "result": "ok"})
	case "POST /toolbox/{h}/files/upload":
		f.uploadFile(w, r)
	case "POST /toolbox/{h}/process/session":
		f.createSession(w, r)
	case "POST /toolbox/{h}/process/session/{sid}/exec":
		f.execSession(w, r)
	case "DELETE /toolbox/{h}/process/session/{sid}":
		f.deleteSession(w, r)
	default:
		writeError(w, http.StatusNotFound, "no route "+route)
	}
}

func routePattern(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(parts) >= 3 && parts[0] == "api" && parts[1] == "sandbox":
		parts[2] = "{h}"
		if len(parts) >= 5 && parts[3] == "ports" {
			parts[4] = "{port}"
			if len(parts) >= 8 && parts[5] == "signed-preview-url" && parts[7] == "expire" {
				parts[6] = "{token}"
			}
		}
	case len(parts) >= 2 && parts[0] == "toolbox":
		parts[1] = "{h}"
		if len(parts) >= 5 && parts[2] == "process" && parts[3] == "session" {
			parts[4] = "{sid}"
		}
	}

	return "/" + strings.Join(parts, "/")
}

func (f *fakeDaytona) create(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)

	var req SandboxRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad body")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.creates = append(f.creates, req)
	f.createRaw = append(f.createRaw, string(raw))
	f.seq++
	sb := &fakeSandbox{
		Sandbox: Sandbox{
			ID:              fmt.Sprintf("sb-%d", f.seq),
			Name:            req.Name,
			Target:          req.Target,
			Class:           "container",
			ToolboxProxyURL: f.server.URL + testToolbox,
		},
		labels:   req.Labels,
		files:    map[string][]byte{},
		sessions: map[string]*fakeSession{},
		services: map[int]string{},
	}
	f.sandboxes[sb.ID] = sb
	f.begin(sb, StateCreating, StateStarted)
	if f.createFails != "" {
		sb.State = StateCreating
		sb.next = f.createFails
		sb.pending = 1
		sb.ErrorReason = f.createReason
	}
	writeJSON(w, f.wire(sb))
}

// begin moves sb to next, through busy after f.delay polls.
func (f *fakeDaytona) begin(sb *fakeSandbox, busy, next string) {
	sb.desired = next
	sb.State = next
	if f.delay > 0 {
		sb.State = busy
		sb.next = next
		sb.pending = f.delay
	}
}

func (f *fakeDaytona) get(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookup(r.URL.Path)
	if sb == nil {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.pending > 0 {
		sb.pending--
		if sb.pending == 0 {
			sb.State = sb.next
		}
	}
	if sb.State == StateDestroyed {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}

	writeJSON(w, f.wire(sb))
}

// lookup finds a sandbox by ID or name, like Daytona does.
func (f *fakeDaytona) lookup(path string) *fakeSandbox {
	handle := strings.Split(strings.TrimPrefix(path, "/api/sandbox/"), "/")[0]
	if sb, ok := f.sandboxes[handle]; ok {
		return sb
	}
	for _, sb := range f.sandboxes {
		if sb.Name == handle && sb.State != StateDestroyed {
			return sb
		}
	}

	return nil
}

func (f *fakeDaytona) transition(w http.ResponseWriter, r *http.Request, apply func(*fakeSandbox) (int, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookup(r.URL.Path)
	if sb == nil || sb.State == StateDestroyed {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.pending > 0 {
		writeError(w, http.StatusConflict, "Sandbox state change in progress")
		return
	}
	if status, msg := apply(sb); status != 0 {
		writeError(w, status, msg)
		return
	}

	writeJSON(w, f.wire(sb))
}

func (f *fakeDaytona) start(sb *fakeSandbox) (int, string) {
	if !isStopped(sb.State) && sb.State != StateStarted {
		return http.StatusBadRequest, "Sandbox is not in a startable state"
	}

	f.begin(sb, StateStarting, StateStarted)
	return 0, ""
}

func (f *fakeDaytona) stop(sb *fakeSandbox) (int, string) {
	if sb.State != StateStarted {
		return http.StatusBadRequest, "Sandbox is not in a stoppable state"
	}

	clear(sb.sessions)
	clear(sb.services)
	f.begin(sb, StateStopping, StateStopped)
	return 0, ""
}

func (f *fakeDaytona) destroy(sb *fakeSandbox) (int, string) {
	clear(sb.sessions)
	clear(sb.services)
	f.begin(sb, StateDestroying, StateDestroyed)
	return 0, ""
}

func (f *fakeDaytona) lookupToolbox(path string) *fakeSandbox {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] != "toolbox" {
		return nil
	}

	sb, ok := f.sandboxes[parts[1]]
	if !ok || sb.State == StateDestroyed {
		return nil
	}

	return sb
}

func (f *fakeDaytona) uploadFile(w http.ResponseWriter, r *http.Request) {
	dest := r.URL.Query().Get("path")
	if dest == "" {
		writeError(w, http.StatusBadRequest, "missing path")
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing file")
		return
	}
	defer func() { _ = file.Close() }()

	content, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read file failed")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookupToolbox(r.URL.Path)
	if sb == nil {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.State != StateStarted {
		writeError(w, http.StatusBadRequest, "Sandbox is not started")
		return
	}

	sb.files[dest] = append([]byte(nil), content...)
	f.uploads = append(f.uploads, fakeUploadRecord{
		sandboxID: sb.ID,
		path:      dest,
		content:   append([]byte(nil), content...),
	})
	w.WriteHeader(http.StatusOK)
}

func (f *fakeDaytona) createSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SessionID == "" {
		writeError(w, http.StatusBadRequest, "bad session request")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookupToolbox(r.URL.Path)
	if sb == nil {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.State != StateStarted {
		writeError(w, http.StatusBadRequest, "Sandbox is not started")
		return
	}

	sb.sessions[body.SessionID] = &fakeSession{id: body.SessionID}
	w.WriteHeader(http.StatusCreated)
}

func (f *fakeDaytona) execSession(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req SessionExecuteRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.Command == "" {
		writeError(w, http.StatusBadRequest, "bad exec request")
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	sessionID := parts[4]

	f.mu.Lock()
	sb := f.lookupToolbox(r.URL.Path)
	if sb == nil {
		f.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sess, ok := sb.sessions[sessionID]
	if !ok {
		f.mu.Unlock()
		writeError(w, http.StatusNotFound, "Session not found")
		return
	}

	sess.commands = append(sess.commands, req)
	f.execs = append(f.execs, fakeExecRecord{
		sandboxID: sb.ID,
		sessionID: sessionID,
		req:       req,
		raw:       string(raw),
	})
	f.cmdSeq++
	cmdID := fmt.Sprintf("cmd-%d", f.cmdSeq)
	sbID := sb.ID
	hook := f.onExec
	rawResp := f.rawExecResponse
	f.rawExecResponse = ""
	if req.RunAsync {
		sess.running = true
	}
	f.mu.Unlock()

	if rawResp != "" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(rawResp))
		return
	}
	if hook != nil {
		resp, status, msg := hook(r.Context(), sbID, sessionID, req)
		if status != 0 {
			writeError(w, status, msg)
			return
		}
		if resp.CmdID == "" {
			resp.CmdID = cmdID
		}
		writeJSON(w, resp)
		return
	}

	if req.RunAsync {
		writeJSON(w, SessionExecuteResponse{CmdID: cmdID})
		return
	}

	code := 0
	writeJSON(w, SessionExecuteResponse{
		CmdID:    cmdID,
		ExitCode: &code,
		Stdout:   "ok\n",
	})
}

func (f *fakeDaytona) deleteSession(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	sessionID := parts[4]

	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookupToolbox(r.URL.Path)
	if sb == nil {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sess, ok := sb.sessions[sessionID]; ok {
		sess.running = false
		delete(sb.sessions, sessionID)
	}
	f.deletedSessions = append(f.deletedSessions, sb.ID+"/"+sessionID)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeDaytona) previewURL(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sb := f.lookup(r.URL.Path)
	if sb == nil || sb.State == StateDestroyed {
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.State != StateStarted {
		writeError(w, http.StatusBadRequest, "Sandbox is not started")
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	port := parts[4]
	writeJSON(w, map[string]string{
		"url":   fmt.Sprintf("https://%s-%s.proxy.daytona.example", port, sb.ID),
		"token": "preview-token",
	})
}

func (f *fakeDaytona) signedPreviewURL(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	port, err := strconv.Atoi(parts[4])
	if err != nil || port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "invalid port")
		return
	}

	secs := 60
	if raw := r.URL.Query().Get("expiresInSeconds"); raw != "" {
		secs, err = strconv.Atoi(raw)
		if err != nil || secs < 1 || secs > maxDemoTTLSeconds {
			writeError(w, http.StatusBadRequest, "invalid expiresInSeconds")
			return
		}
	}

	f.mu.Lock()
	sb := f.lookup(r.URL.Path)
	if sb == nil || sb.State == StateDestroyed {
		f.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	if sb.State != StateStarted {
		f.mu.Unlock()
		writeError(w, http.StatusBadRequest, "Sandbox is not started")
		return
	}

	rawResp := f.rawPreviewResponse
	f.rawPreviewResponse = ""
	if rawResp != "" {
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(rawResp))
		return
	}

	f.previewSeq++
	tok := fmt.Sprintf("signed-tok-%d", f.previewSeq)
	f.previews[tok] = &fakePreviewToken{
		sandboxID: sb.ID,
		port:      port,
		token:     tok,
		expiresAt: f.now().Add(time.Duration(secs) * time.Second),
	}
	f.previewRequests = append(f.previewRequests, fakePreviewRequest{
		sandboxID:        sb.ID,
		port:             port,
		expiresInSeconds: secs,
	})
	resp := SignedPreviewURL{
		SandboxID: sb.ID,
		Port:      port,
		Token:     tok,
		URL:       fmt.Sprintf("%s/preview/%s/%d/%s", f.server.URL, sb.ID, port, tok),
	}
	f.mu.Unlock()

	writeJSON(w, resp)
}

func (f *fakeDaytona) expireSignedPreviewURL(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	port, err := strconv.Atoi(parts[4])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid port")
		return
	}
	token := parts[6]

	f.mu.Lock()
	sb := f.lookup(r.URL.Path)
	hook := f.onExpirePreview
	if sb == nil || sb.State == StateDestroyed {
		f.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sbID := sb.ID
	f.mu.Unlock()

	if hook != nil {
		if status, msg := hook(sbID, port, token); status != 0 {
			writeError(w, status, msg)
			return
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.previews[token]
	if !ok || rec.sandboxID != sbID || rec.port != port {
		writeError(w, http.StatusNotFound, "Preview token not found")
		return
	}

	rec.revoked = true
	f.expiredTokens = append(f.expiredTokens, fmt.Sprintf("%s:%d:%s", sbID, port, token))
	w.WriteHeader(http.StatusNoContent)
}

// servePreview simulates opening a Daytona signed preview URL directly in a browser
// without Daytona API keys or forge credentials.
func (f *fakeDaytona) servePreview(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 4 {
		http.Error(w, "invalid preview path", http.StatusNotFound)
		return
	}

	sbID := parts[1]
	port, err := strconv.Atoi(parts[2])
	if err != nil {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}
	token := parts[3]

	f.mu.Lock()
	defer f.mu.Unlock()

	rec, ok := f.previews[token]
	if !ok || rec.sandboxID != sbID || rec.port != port {
		http.Error(w, "invalid preview token", http.StatusUnauthorized)
		return
	}
	if rec.revoked {
		http.Error(w, "preview token revoked", http.StatusGone)
		return
	}
	if !f.now().Before(rec.expiresAt) {
		http.Error(w, "preview token expired", http.StatusGone)
		return
	}

	sb, ok := f.sandboxes[sbID]
	if !ok || sb.State != StateStarted {
		http.Error(w, "sandbox not running", http.StatusServiceUnavailable)
		return
	}

	body, listening := sb.services[port]
	if !listening {
		http.Error(w, "no service listening on port", http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, body)
}

// wire returns the vendor JSON, including an env canary that must never
// reach broker records or results.
func (f *fakeDaytona) wire(sb *fakeSandbox) map[string]any {
	return map[string]any{
		"id":              sb.ID,
		"name":            sb.Name,
		"state":           sb.State,
		"desiredState":    sb.desired,
		"errorReason":     sb.ErrorReason,
		"target":          sb.Target,
		"sandboxClass":    sb.Class,
		"toolboxProxyUrl": sb.ToolboxProxyURL,
		"labels":          sb.labels,
		"env":             map[string]string{"SECRET": envCanary},
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"statusCode": status,
		"error":      http.StatusText(status),
		"message":    msg,
	})
}
