package trigger_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/trigger"
	"github.com/r59q/forge-tools/forge-reactor/library/reactor"
)

type fakeLogResp struct {
	status   int
	body     string
	location string
}

type fakeForge struct {
	kind forgeauth.Kind

	mu                sync.Mutex
	repoCalls         int
	pipelineCalls     int
	listPipelineCalls int
	definitionCalls   int
	jobsCalls         int
	logCalls          int
	logJobIDs         []string

	repoJSON       string
	repoStatus     int
	pipelinesByID  map[string]string
	pipelinePages  map[int]string
	pipelineStatus int
	defsJSON       string
	defsStatus     int
	jobsByPipeline map[string]string
	jobsStatus     int
	logsByJob      map[string]fakeLogResp
}

func newGitHubFake(repoPath, defaultBranch string) *fakeForge {
	return &fakeForge{
		kind: forgeauth.GitHub,
		repoJSON: fmt.Sprintf(
			`{"id":1,"full_name":%q,"default_branch":%q,"private":false,"html_url":"https://github.com/%s"}`,
			repoPath, defaultBranch, repoPath,
		),
		pipelinesByID:  map[string]string{},
		pipelinePages:  map[int]string{},
		jobsByPipeline: map[string]string{},
		logsByJob:      map[string]fakeLogResp{},
	}
}

func (f *fakeForge) counts() (repos, pipes, lists, defs, jobs, logs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.repoCalls, f.pipelineCalls, f.listPipelineCalls, f.definitionCalls, f.jobsCalls, f.logCalls
}

func (f *fakeForge) requestedLogJobs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.logJobIDs))
	copy(out, f.logJobIDs)
	return out
}

func (f *fakeForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.EscapedPath()
	w.Header().Set("Content-Type", "application/json")

	switch f.kind {
	case forgeauth.GitHub:
		f.serveGitHub(w, r, p)
	case forgeauth.GitLab:
		f.serveGitLab(w, r, p)
	case forgeauth.Forgejo:
		f.serveForgejo(w, r, p)
	default:
		http.Error(w, "unsupported kind", http.StatusInternalServerError)
	}
}

func (f *fakeForge) serveGitHub(w http.ResponseWriter, r *http.Request, p string) {
	switch {
	case strings.HasSuffix(p, "/actions/workflows"):
		f.mu.Lock()
		f.definitionCalls++
		status, body := f.defsStatus, f.defsJSON
		f.mu.Unlock()
		writeStatusOrBody(w, status, body, `{"total_count":0,"workflows":[]}`)
	case strings.HasSuffix(p, "/actions/runs"):
		f.serveListPipelines(w, r, `{"total_count":0,"workflow_runs":[]}`)
	case strings.Contains(p, "/actions/runs/") && strings.HasSuffix(p, "/jobs"):
		id := extractBetween(p, "/actions/runs/", "/jobs")
		f.serveJobs(w, id, `{"total_count":0,"jobs":[]}`)
	case strings.Contains(p, "/actions/runs/"):
		id := strings.Split(p, "/actions/runs/")[1]
		f.serveGetPipeline(w, id)
	case strings.Contains(p, "/actions/jobs/") && strings.HasSuffix(p, "/logs"):
		id := extractBetween(p, "/actions/jobs/", "/logs")
		f.serveJobLog(w, id)
	default:
		f.serveRepo(w)
	}
}

func (f *fakeForge) serveGitLab(w http.ResponseWriter, r *http.Request, p string) {
	switch {
	case strings.HasSuffix(p, "/pipelines"):
		f.serveListPipelines(w, r, `[]`)
	case strings.Contains(p, "/pipelines/") && strings.HasSuffix(p, "/jobs"):
		id := extractBetween(p, "/pipelines/", "/jobs")
		f.serveJobs(w, id, `[]`)
	case strings.Contains(p, "/pipelines/"):
		id := strings.Split(p, "/pipelines/")[1]
		f.serveGetPipeline(w, id)
	case strings.Contains(p, "/jobs/") && strings.HasSuffix(p, "/trace"):
		id := extractBetween(p, "/jobs/", "/trace")
		f.serveJobLog(w, id)
	default:
		f.serveRepo(w)
	}
}

func (f *fakeForge) serveForgejo(w http.ResponseWriter, r *http.Request, p string) {
	switch {
	case strings.HasSuffix(p, "/actions/runs"):
		f.serveListPipelines(w, r, `{"total_count":0,"workflow_runs":[]}`)
	case strings.Contains(p, "/actions/runs/") && strings.HasSuffix(p, "/jobs"):
		id := extractBetween(p, "/actions/runs/", "/jobs")
		f.serveJobs(w, id, `[]`)
	case strings.Contains(p, "/actions/runs/"):
		id := strings.Split(p, "/actions/runs/")[1]
		f.serveGetPipeline(w, id)
	case strings.Contains(p, "/actions/jobs/") && strings.HasSuffix(p, "/logs"):
		id := extractBetween(p, "/actions/jobs/", "/logs")
		f.serveJobLog(w, id)
	default:
		f.serveRepo(w)
	}
}

func (f *fakeForge) serveRepo(w http.ResponseWriter) {
	f.mu.Lock()
	f.repoCalls++
	status, body := f.repoStatus, f.repoJSON
	f.mu.Unlock()
	writeStatusOrBody(w, status, body, "")
}

func (f *fakeForge) serveGetPipeline(w http.ResponseWriter, id string) {
	f.mu.Lock()
	f.pipelineCalls++
	status := f.pipelineStatus
	body, ok := f.pipelinesByID[id]
	f.mu.Unlock()
	if status >= 400 {
		writeForgeError(w, status)
		return
	}
	if !ok {
		writeForgeError(w, http.StatusNotFound)
		return
	}
	fmt.Fprint(w, body)
}

func (f *fakeForge) serveListPipelines(w http.ResponseWriter, r *http.Request, empty string) {
	page := 1
	_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
	f.mu.Lock()
	f.listPipelineCalls++
	status := f.pipelineStatus
	body, ok := f.pipelinePages[page]
	_, hasNext := f.pipelinePages[page+1]
	f.mu.Unlock()
	if status >= 400 {
		writeForgeError(w, status)
		return
	}
	if hasNext {
		w.Header().Set("Link", fmt.Sprintf(`<http://example/runs?page=%d>; rel="next"`, page+1))
	}
	if !ok {
		fmt.Fprint(w, empty)
		return
	}
	fmt.Fprint(w, body)
}

func (f *fakeForge) serveJobs(w http.ResponseWriter, pipelineID, empty string) {
	f.mu.Lock()
	f.jobsCalls++
	status := f.jobsStatus
	body, ok := f.jobsByPipeline[pipelineID]
	f.mu.Unlock()
	if status >= 400 {
		writeForgeError(w, status)
		return
	}
	if !ok {
		fmt.Fprint(w, empty)
		return
	}
	fmt.Fprint(w, body)
}

func (f *fakeForge) serveJobLog(w http.ResponseWriter, jobID string) {
	f.mu.Lock()
	f.logCalls++
	f.logJobIDs = append(f.logJobIDs, jobID)
	resp, ok := f.logsByJob[jobID]
	f.mu.Unlock()
	if !ok {
		writeForgeError(w, http.StatusNotFound)
		return
	}
	if resp.status >= 300 && resp.status < 400 {
		if resp.location != "" {
			w.Header().Set("Location", resp.location)
		}
		w.WriteHeader(resp.status)
		return
	}
	if resp.status >= 400 {
		writeForgeError(w, resp.status)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, resp.body)
}

func writeStatusOrBody(w http.ResponseWriter, status int, body, fallback string) {
	if status >= 400 {
		writeForgeError(w, status)
		return
	}
	if body == "" {
		body = fallback
	}
	fmt.Fprint(w, body)
}

func writeForgeError(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"message":"forge status %d"}`, status)
}

func extractBetween(s, start, end string) string {
	_, after, ok := strings.Cut(s, start)
	if !ok {
		return ""
	}
	before, _, ok := strings.Cut(after, end)
	if !ok {
		return ""
	}
	return before
}

func startFakeForgeSource(t *testing.T, id string, ff *fakeForge) trigger.Source {
	t.Helper()
	srv := httptest.NewServer(ff)
	t.Cleanup(srv.Close)

	return trigger.Source{
		ID: id,
		Session: &forgeauth.Session{
			Kind:    ff.kind,
			BaseURL: srv.URL,
			Client:  srv.Client(),
		},
	}
}

type fakeProxyConn struct {
	id   string
	name string
	kind forgeauth.Kind
	h    http.Handler
}

func startFakeConnectorProxy(t *testing.T, token string, conns []fakeProxyConn, listStatus int) *connector.Client {
	t.Helper()

	byID := make(map[string]fakeProxyConn, len(conns))
	for _, c := range conns {
		byID[c.id] = c
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connections" {
			if r.Header.Get("Authorization") != "Bearer "+token {
				writeForgeError(w, http.StatusUnauthorized)
				return
			}
			if listStatus >= 400 {
				writeForgeError(w, listStatus)
				return
			}
			items := make([]map[string]string, 0, len(conns))
			for _, c := range conns {
				items = append(items, map[string]string{
					"id":     c.id,
					"name":   c.name,
					"kind":   string(c.kind),
					"status": "ok",
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"connections": items})
			return
		}

		if strings.HasPrefix(r.URL.Path, "/c/") {
			rest := strings.TrimPrefix(r.URL.Path, "/c/")
			id, sub, ok := strings.Cut(rest, "/")
			if !ok {
				writeForgeError(w, http.StatusNotFound)
				return
			}
			c, exists := byID[id]
			if !exists {
				writeForgeError(w, http.StatusNotFound)
				return
			}

			r2 := r.Clone(r.Context())
			r2.URL.Path = "/" + sub
			if r.URL.RawPath != "" {
				rawRest := strings.TrimPrefix(r.URL.RawPath, "/c/")
				_, rawSub, _ := strings.Cut(rawRest, "/")
				r2.URL.RawPath = "/" + rawSub
			}
			c.h.ServeHTTP(w, r2)
			return
		}

		writeForgeError(w, http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	client, err := connector.New(connector.Config{
		URL:         srv.URL,
		Credentials: forgeauth.StaticToken(token),
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("connector.New: %v", err)
	}

	return client
}

func deployTriggerConfig(origins ...string) blueprint.TriggerConfig {
	return blueprint.TriggerConfig{
		Event: trigger.EventPipelineCompleted,
		Filter: blueprint.EventFilter{
			Repositories:      []string{"acme/*"},
			DefaultBranchOnly: true,
			Pipelines:         []string{"deploy"},
			Results:           []string{"failure"},
			Origins:           origins,
		},
		Collect: blueprint.TriggerCollect{
			JobsOverview: true,
			PipelineLogs: true,
		},
	}
}

func mustPipelineEvent(t *testing.T, id, source, conn, repo string, origin reactor.Origin, data trigger.PipelineEventData) reactor.Event {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal event data: %v", err)
	}

	return reactor.Event{
		ID:         id,
		Type:       trigger.EventPipelineCompleted,
		Origin:     origin,
		Source:     source,
		Connection: conn,
		Repository: repo,
		Data:       raw,
	}
}
