// Command fake_upstream runs a disposable local fake Daytona and forge-connector
// HTTP upstream for repeatable forge-environments integration checks.
// It uses only the Go standard library and requires no paid vendor key or
// external network access.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type sandbox struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	State           string `json:"state"`
	Target          string `json:"target,omitempty"`
	Class           string `json:"class,omitempty"`
	ToolboxProxyURL string `json:"toolboxProxyUrl,omitempty"`

	dir          string
	sessions     map[string]bool
	sessionPGIDs map[string][]int
}

type preview struct {
	sandboxID string
	port      int
	expiresAt time.Time
}

type fakeEnv struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type upstream struct {
	daytonaKey     string
	connectorToken string
	baseURL        string

	mu               sync.Mutex
	seq              int
	cmdSeq           int
	envSeq           int64
	sandboxes        map[string]*sandbox
	previews         map[string]*preview
	ghEnvs           map[string]fakeEnv
	deletedSandboxes int
	revokedPreviews  int
}

func main() {
	var (
		listen         string
		urlFile        string
		daytonaKey     string
		connectorToken string
	)
	flag.StringVar(&listen, "listen", "127.0.0.1:0", "loopback address to listen on")
	flag.StringVar(&urlFile, "url-file", "", "optional file to write the listening base URL")
	flag.StringVar(&daytonaKey, "daytona-key", os.Getenv("FAKE_DAYTONA_API_KEY"), "expected Daytona bearer key")
	flag.StringVar(&connectorToken, "connector-token", os.Getenv("FAKE_CONNECTOR_TOKEN"), "expected connector bearer token")
	flag.Parse()

	if daytonaKey == "" || connectorToken == "" {
		log.Fatal("daytona-key and connector-token are required")
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}

	u := &upstream{
		daytonaKey:     daytonaKey,
		connectorToken: connectorToken,
		baseURL:        "http://" + ln.Addr().String(),
		sandboxes:      map[string]*sandbox{},
		previews:       map[string]*preview{},
		ghEnvs:         map[string]fakeEnv{},
	}
	defer u.cleanupAll()

	srv := &http.Server{
		Handler:           http.HandlerFunc(u.serve),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if urlFile != "" {
		if err := os.WriteFile(urlFile, []byte(u.baseURL+"\n"), 0o600); err != nil {
			log.Fatalf("write url-file: %v", err)
		}
	}
	fmt.Println("READY", u.baseURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
}

func (u *upstream) cleanupAll() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, sb := range u.sandboxes {
		killSandboxProcesses(sb)
		if sb.dir != "" {
			_ = os.RemoveAll(sb.dir)
			sb.dir = ""
		}
	}
}

func killSandboxProcesses(sb *sandbox) {
	for sid, pgids := range sb.sessionPGIDs {
		killPGIDs(pgids)
		delete(sb.sessionPGIDs, sid)
	}
}

func killPGIDs(pgids []int) {
	for _, pgid := range pgids {
		if pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}
}

func (u *upstream) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(path, "/")

	switch {
	case path == "_debug/state" && r.Method == http.MethodGet:
		u.handleDebugState(w)
	case len(parts) >= 4 && parts[0] == "preview":
		u.handlePreview(w, r, parts[1], parts[2], parts[3])
	case parts[0] == "connector":
		u.serveConnector(w, r, parts[1:])
	case parts[0] == "api" || parts[0] == "toolbox":
		u.serveDaytona(w, r, path, parts)
	default:
		writeError(w, http.StatusNotFound, "unknown route")
	}
}

func (u *upstream) handleDebugState(w http.ResponseWriter) {
	u.mu.Lock()
	activeSB := 0
	for _, sb := range u.sandboxes {
		if sb.State != "destroyed" {
			activeSB++
		}
	}
	state := map[string]int{
		"activeSandboxes":  activeSB,
		"activePreviews":   len(u.previews),
		"deletedSandboxes": u.deletedSandboxes,
		"revokedPreviews":  u.revokedPreviews,
	}
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, state)
}

func (u *upstream) serveDaytona(w http.ResponseWriter, r *http.Request, path string, parts []string) {
	if r.Header.Get("Authorization") != "Bearer "+u.daytonaKey {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	switch {
	case r.Method == http.MethodPost && path == "api/sandbox":
		u.handleCreateSandbox(w, r)
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "api" && parts[1] == "sandbox":
		u.handleGetSandbox(w, parts[2])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "api" && parts[1] == "sandbox" && parts[3] == "stop":
		u.handleStopSandbox(w, parts[2])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "api" && parts[1] == "sandbox" && parts[3] == "start":
		u.handleStartSandbox(w, parts[2])
	case r.Method == http.MethodDelete && len(parts) == 3 && parts[0] == "api" && parts[1] == "sandbox":
		u.handleDeleteSandbox(w, parts[2])
	case r.Method == http.MethodGet && len(parts) == 6 && parts[0] == "api" && parts[1] == "sandbox" &&
		parts[3] == "ports" && parts[5] == "signed-preview-url":
		u.handleSignedPreview(w, r, parts[2], parts[4])
	case r.Method == http.MethodPost && len(parts) == 8 && parts[0] == "api" && parts[1] == "sandbox" &&
		parts[3] == "ports" && parts[5] == "signed-preview-url" && parts[7] == "expire":
		u.handleExpirePreview(w, parts[6])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "toolbox" && parts[2] == "files" && parts[3] == "upload":
		u.handleUploadFile(w, r, parts[1])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "toolbox" && parts[2] == "process" && parts[3] == "session":
		u.handleCreateSession(w, r, parts[1])
	case r.Method == http.MethodPost && len(parts) == 6 && parts[0] == "toolbox" && parts[2] == "process" &&
		parts[3] == "session" && parts[5] == "exec":
		u.handleExecSession(w, r, parts[1], parts[4])
	case r.Method == http.MethodDelete && len(parts) == 5 && parts[0] == "toolbox" && parts[2] == "process" && parts[3] == "session":
		u.handleDeleteSession(w, parts[1], parts[4])
	default:
		writeError(w, http.StatusNotFound, "unknown daytona route")
	}
}

func (u *upstream) handleCreateSandbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string `json:"name"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad create body")
		return
	}

	dir, err := os.MkdirTemp("", "fake-daytona-sb-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot create sandbox dir")
		return
	}

	u.mu.Lock()
	u.seq++
	sb := &sandbox{
		ID:              fmt.Sprintf("sb-%d", u.seq),
		Name:            req.Name,
		State:           "started",
		Target:          req.Target,
		Class:           "container",
		ToolboxProxyURL: u.baseURL + "/toolbox",
		dir:             dir,
		sessions:        map[string]bool{},
		sessionPGIDs:    map[string][]int{},
	}
	u.sandboxes[sb.ID] = sb
	u.mu.Unlock()

	writeJSON(w, http.StatusOK, sb)
}

func (u *upstream) lookupLocked(handle string) *sandbox {
	if sb, ok := u.sandboxes[handle]; ok {
		return sb
	}
	for _, sb := range u.sandboxes {
		if sb.Name == handle && sb.State != "destroyed" {
			return sb
		}
	}
	return nil
}

func (u *upstream) handleGetSandbox(w http.ResponseWriter, handle string) {
	u.mu.Lock()
	sb := u.lookupLocked(handle)
	if sb == nil || sb.State == "destroyed" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	out := *sb
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (u *upstream) handleStopSandbox(w http.ResponseWriter, handle string) {
	u.mu.Lock()
	sb := u.lookupLocked(handle)
	if sb == nil || sb.State == "destroyed" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	killSandboxProcesses(sb)
	u.revokeSandboxPreviewsLocked(sb.ID)
	sb.State = "stopped"
	out := *sb
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (u *upstream) handleStartSandbox(w http.ResponseWriter, handle string) {
	u.mu.Lock()
	sb := u.lookupLocked(handle)
	if sb == nil || sb.State == "destroyed" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	sb.State = "started"
	out := *sb
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (u *upstream) handleDeleteSandbox(w http.ResponseWriter, handle string) {
	u.mu.Lock()
	sb := u.lookupLocked(handle)
	if sb == nil || sb.State == "destroyed" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "Sandbox not found")
		return
	}
	killSandboxProcesses(sb)
	u.revokeSandboxPreviewsLocked(sb.ID)
	if sb.dir != "" {
		_ = os.RemoveAll(sb.dir)
		sb.dir = ""
	}
	sb.State = "destroyed"
	u.deletedSandboxes++
	out := *sb
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (u *upstream) revokeSandboxPreviewsLocked(sbID string) {
	for tok, p := range u.previews {
		if p.sandboxID == sbID {
			delete(u.previews, tok)
			u.revokedPreviews++
		}
	}
}

func (u *upstream) handleSignedPreview(w http.ResponseWriter, r *http.Request, handle, portRaw string) {
	port, err := strconv.Atoi(portRaw)
	if err != nil || port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "bad port")
		return
	}
	ttlSecs := 3600
	if raw := r.URL.Query().Get("expiresInSeconds"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			ttlSecs = parsed
		}
	}

	u.mu.Lock()
	sb := u.lookupLocked(handle)
	if sb == nil || sb.State != "started" {
		u.mu.Unlock()
		writeError(w, http.StatusBadRequest, "sandbox unavailable")
		return
	}
	tok := randomToken()
	u.previews[tok] = &preview{
		sandboxID: sb.ID,
		port:      port,
		expiresAt: time.Now().Add(time.Duration(ttlSecs) * time.Second),
	}
	resp := map[string]any{
		"sandboxId": sb.ID,
		"port":      port,
		"token":     tok,
		"url":       fmt.Sprintf("%s/preview/%s/%d/%s", u.baseURL, sb.ID, port, tok),
	}
	u.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (u *upstream) handleExpirePreview(w http.ResponseWriter, tok string) {
	u.mu.Lock()
	if _, ok := u.previews[tok]; ok {
		delete(u.previews, tok)
		u.revokedPreviews++
	}
	u.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (u *upstream) handlePreview(w http.ResponseWriter, r *http.Request, sbID, portRaw, tok string) {
	port, err := strconv.Atoi(portRaw)
	if err != nil {
		writeError(w, http.StatusNotFound, "demo not found")
		return
	}

	u.mu.Lock()
	p, ok := u.previews[tok]
	sb := u.sandboxes[sbID]
	valid := ok && p.sandboxID == sbID && p.port == port && time.Now().Before(p.expiresAt) && sb != nil && sb.State == "started"
	u.mu.Unlock()

	if !valid {
		writeError(w, http.StatusNotFound, "demo unavailable")
		return
	}

	target, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		writeError(w, http.StatusBadGateway, "bad target")
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	r.URL.Path = "/"
	proxy.ServeHTTP(w, r)
}

func (u *upstream) handleUploadFile(w http.ResponseWriter, r *http.Request, sbID string) {
	relPath := r.URL.Query().Get("path")
	cleaned := filepath.Clean(relPath)
	if relPath == "" || filepath.IsAbs(cleaned) || cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		writeError(w, http.StatusBadRequest, "bad path")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing file")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 2<<20))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read file failed")
		return
	}

	u.mu.Lock()
	sb, ok := u.sandboxes[sbID]
	if !ok || sb.State != "started" || sb.dir == "" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "sandbox unavailable")
		return
	}
	dir := sb.dir
	u.mu.Unlock()

	dest := filepath.Join(dir, cleaned)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "mkdir failed")
		return
	}
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, "write failed")
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (u *upstream) handleCreateSession(w http.ResponseWriter, r *http.Request, sbID string) {
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SessionID == "" {
		writeError(w, http.StatusBadRequest, "bad session")
		return
	}
	u.mu.Lock()
	sb, ok := u.sandboxes[sbID]
	if !ok || sb.State != "started" {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "sandbox unavailable")
		return
	}
	sb.sessions[body.SessionID] = true
	u.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
}

func (u *upstream) handleExecSession(w http.ResponseWriter, r *http.Request, sbID, sid string) {
	var req struct {
		Command  string `json:"command"`
		RunAsync bool   `json:"runAsync"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad exec")
		return
	}
	u.mu.Lock()
	sb, ok := u.sandboxes[sbID]
	if !ok || sb.State != "started" || !sb.sessions[sid] {
		u.mu.Unlock()
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	dir := sb.dir
	u.cmdSeq++
	cmdID := fmt.Sprintf("cmd-%d", u.cmdSeq)
	u.mu.Unlock()

	if req.RunAsync {
		cmd := exec.Command("sh", "-c", req.Command)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			writeError(w, http.StatusInternalServerError, "start failed")
			return
		}
		pgid := cmd.Process.Pid
		u.mu.Lock()
		if cur, exists := u.sandboxes[sbID]; exists && cur.State == "started" && cur.sessions[sid] {
			cur.sessionPGIDs[sid] = append(cur.sessionPGIDs[sid], pgid)
			u.mu.Unlock()
		} else {
			u.mu.Unlock()
			killPGIDs([]int{pgid})
		}
		go func() { _ = cmd.Wait() }()
		writeJSON(w, http.StatusOK, map[string]any{"cmdId": cmdID})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", req.Command)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		writeError(w, http.StatusInternalServerError, "start failed")
		return
	}
	pgid := cmd.Process.Pid
	u.mu.Lock()
	if cur, exists := u.sandboxes[sbID]; exists {
		cur.sessionPGIDs[sid] = append(cur.sessionPGIDs[sid], pgid)
	}
	u.mu.Unlock()

	err := cmd.Wait()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			writeError(w, http.StatusGatewayTimeout, "exec failed")
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cmdId":    cmdID,
		"exitCode": exitCode,
		"stdout":   stdout.String(),
		"stderr":   stderr.String(),
	})
}

func (u *upstream) handleDeleteSession(w http.ResponseWriter, sbID, sid string) {
	u.mu.Lock()
	if sb, ok := u.sandboxes[sbID]; ok {
		killPGIDs(sb.sessionPGIDs[sid])
		delete(sb.sessionPGIDs, sid)
		delete(sb.sessions, sid)
	}
	u.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (u *upstream) serveConnector(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Header.Get("Authorization") != "Bearer "+u.connectorToken {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	if r.Method == http.MethodGet && len(parts) == 1 && parts[0] == "connections" {
		writeJSON(w, http.StatusOK, map[string]any{
			"connections": []map[string]string{
				{"id": "gh", "name": "fake-github", "kind": "github", "status": "ok"},
				{"id": "gl", "name": "fake-gitlab", "kind": "gitlab", "status": "ok"},
				{"id": "fj", "name": "fake-forgejo", "kind": "forgejo", "status": "ok"},
			},
		})
		return
	}

	// /connector/c/gh/repos/{owner}/{repo}/environments
	if r.Method == http.MethodGet && len(parts) == 6 && parts[0] == "c" && parts[1] == "gh" && parts[2] == "repos" && parts[5] == "environments" {
		prefix := parts[3] + "/" + parts[4] + "/"
		u.mu.Lock()
		envs := []fakeEnv{}
		for key, env := range u.ghEnvs {
			if strings.HasPrefix(key, prefix) {
				envs = append(envs, env)
			}
		}
		u.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"environments": envs})
		return
	}

	// /connector/c/gh/repos/{owner}/{repo}/environments/{name}
	if len(parts) == 7 && parts[0] == "c" && parts[1] == "gh" && parts[2] == "repos" && parts[5] == "environments" {
		key := parts[3] + "/" + parts[4] + "/" + parts[6]
		name := parts[6]
		u.handleFakeGitHubEnv(w, r, key, name)
		return
	}

	writeError(w, http.StatusNotFound, "unknown connector route")
}

func (u *upstream) handleFakeGitHubEnv(w http.ResponseWriter, r *http.Request, key, name string) {
	u.mu.Lock()
	defer u.mu.Unlock()

	switch r.Method {
	case http.MethodGet:
		env, ok := u.ghEnvs[key]
		if !ok {
			writeError(w, http.StatusNotFound, "Not Found")
			return
		}
		writeJSON(w, http.StatusOK, env)
	case http.MethodPut:
		u.envSeq++
		now := time.Now().UTC()
		env := fakeEnv{
			ID:        u.envSeq,
			Name:      name,
			HTMLURL:   u.baseURL + "/github/environments/" + url.PathEscape(name),
			CreatedAt: now,
			UpdatedAt: now,
		}
		u.ghEnvs[key] = env
		writeJSON(w, http.StatusOK, env)
	case http.MethodDelete:
		if _, ok := u.ghEnvs[key]; !ok {
			writeError(w, http.StatusNotFound, "Not Found")
			return
		}
		delete(u.ghEnvs, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func randomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, statusCode int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, statusCode int, msg string) {
	writeJSON(w, statusCode, map[string]any{"statusCode": statusCode, "message": msg})
}
