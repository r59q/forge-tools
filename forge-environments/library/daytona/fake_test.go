package daytona

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

// fakeSandbox is one simulated sandbox. pending counts the GETs before
// state becomes next, to simulate delayed readiness.
type fakeSandbox struct {
	Sandbox
	desired string
	next    string
	pending int
	labels  map[string]string
}

// fakeDaytona simulates the Daytona sandbox API without network rentals.
type fakeDaytona struct {
	t      *testing.T
	server *httptest.Server

	mu         sync.Mutex
	seq        int
	delay      int
	sandboxes  map[string]*fakeSandbox
	calls      []string
	failNext   map[string]int
	creates    []SandboxRequest
	headers    []http.Header
	holdCreate bool
	// createFails makes created sandboxes end in this state with createReason.
	createFails  string
	createReason string
	createRaw    []string
}

func newFakeDaytona(t *testing.T) *fakeDaytona {
	t.Helper()

	f := &fakeDaytona{
		t:         t,
		sandboxes: map[string]*fakeSandbox{},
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

// update changes fake settings under the lock.
func (f *fakeDaytona) update(change func(*fakeDaytona)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeDaytona) serve(w http.ResponseWriter, r *http.Request) {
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
	case "POST /toolbox/{h}/process/execute":
		writeJSON(w, map[string]any{"exitCode": 0, "result": "ok"})
	default:
		writeError(w, http.StatusNotFound, "no route "+route)
	}
}

func routePattern(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(parts) >= 3 && parts[0] == "api" && parts[1] == "sandbox":
		parts[2] = "{h}"
	case len(parts) >= 2 && parts[0] == "toolbox":
		parts[1] = "{h}"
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
		labels: req.Labels,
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

	f.begin(sb, StateStopping, StateStopped)
	return 0, ""
}

func (f *fakeDaytona) destroy(sb *fakeSandbox) (int, string) {
	f.begin(sb, StateDestroying, StateDestroyed)
	return 0, ""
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
