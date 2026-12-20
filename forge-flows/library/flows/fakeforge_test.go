package flows_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/flows"
)

type fakeWorkflow struct {
	ID   int64
	Name string
	Path string
}

type fakeRun struct {
	ID         int64
	WorkflowID int64
	Name       string
	Title      string
	HeadBranch string
	HeadSHA    string
	Status     string
	Conclusion string
	Attempt    int64
	WebURL     string
}

type fakeJob struct {
	ID         int64
	RunID      int64
	Name       string
	Status     string
	Conclusion string
	WebURL     string
	LogBody    string
	LogStatus  int
}

type recordedPR struct {
	Number       int64
	Title        string
	Description  string
	SourceBranch string
	TargetBranch string
	HeadCommit   string
	BaseCommit   string
	Draft        bool
	State        string
	WebURL       string
}

// fakeForge simulates only the external forge boundary: a GitHub-compatible
// REST API (repositories, actions, code, changes) and a real bare Git
// repository served over smart HTTP via git http-backend.
type fakeForge struct {
	t             testing.TB
	repoPath      string
	defaultBranch string
	rootDir       string
	bareDir       string
	gitPath       string
	apiServer     *httptest.Server
	gitServer     *httptest.Server
	cleanups      []func()

	mu            sync.Mutex
	workflows     []fakeWorkflow
	runsByID      map[string]fakeRun
	runOrder      []string
	jobsByRun     map[string][]fakeJob
	jobsByID      map[string]fakeJob
	prs           []recordedPR
	nextPRNumber  int64
	repoCalls     int
	pipelineCalls int
	jobListCalls  int
	logCalls      int
	gitPushCalls  int
	prCreateCalls int
	mergeCalls    int
	failPRCreate  bool
}

func newFakeForge(t testing.TB, repoPath, defaultBranch string) *fakeForge {
	t.Helper()
	f, cleanup := newFakeForgeRaw(t, repoPath, defaultBranch)
	t.Cleanup(cleanup)
	return f
}

func newFakeForgeRaw(t testing.TB, repoPath, defaultBranch string) (*fakeForge, func()) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		if t != nil {
			t.Skip("git not on PATH")
		}
		panic("git not on PATH")
	}

	root, err := os.MkdirTemp("", "forge-flows-e2e-forge-*")
	if err != nil {
		panic(err)
	}
	bareDir := filepath.Join(root, filepath.FromSlash(repoPath)+".git")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		_ = os.RemoveAll(root)
		panic(err)
	}

	f := &fakeForge{
		t:             t,
		repoPath:      repoPath,
		defaultBranch: defaultBranch,
		rootDir:       root,
		bareDir:       bareDir,
		gitPath:       gitPath,
		runsByID:      make(map[string]fakeRun),
		jobsByRun:     make(map[string][]fakeJob),
		jobsByID:      make(map[string]fakeJob),
		nextPRNumber:  1,
		workflows: []fakeWorkflow{
			{ID: 42, Name: "deploy", Path: ".github/workflows/deploy.yml"},
			{ID: 43, Name: "lint", Path: ".github/workflows/lint.yml"},
		},
	}
	f.cleanups = append(f.cleanups, func() { _ = os.RemoveAll(root) })

	f.runGit(bareDir, "init", "-q", "--bare", "-b", defaultBranch, "--object-format=sha1", ".")
	for _, kv := range [][2]string{
		{"http.receivepack", "true"},
		{"receive.fsckObjects", "true"},
		{"uploadpack.allowFilter", "true"},
		{"uploadpack.allowAnySHA1InWant", "true"},
	} {
		f.runGit(bareDir, "config", kv[0], kv[1])
	}

	cgiBackend := &cgi.Handler{
		Path:   gitPath,
		Args:   []string{"http-backend"},
		Env:    append(cleanGitEnv(root), "GIT_PROJECT_ROOT="+root, "GIT_HTTP_EXPORT_ALL=1"),
		Stderr: io.Discard,
	}

	f.gitServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			f.mu.Lock()
			f.gitPushCalls++
			f.mu.Unlock()
		}
		cgiBackend.ServeHTTP(w, r)
	}))
	f.cleanups = append(f.cleanups, f.gitServer.Close)

	f.apiServer = httptest.NewServer(http.HandlerFunc(f.handleAPI))
	f.cleanups = append(f.cleanups, f.apiServer.Close)

	cleanup := func() {
		for i := len(f.cleanups) - 1; i >= 0; i-- {
			f.cleanups[i]()
		}
	}

	return f, cleanup
}

func (f *fakeForge) source(connID string) flows.Source {
	return flows.Source{
		ID: connID,
		Session: &forgeauth.Session{
			Kind:    forgeauth.GitHub,
			BaseURL: f.apiServer.URL,
			Client:  f.apiServer.Client(),
		},
		Git: &forgeauth.GitRemote{
			BaseURL: f.gitServer.URL,
			Client:  f.gitServer.Client(),
		},
	}
}

func (f *fakeForge) seedCommit(branch, message string, files map[string]string) string {
	work, err := os.MkdirTemp(f.rootDir, "seed-*")
	if err != nil {
		f.failf("mktemp seed: %v", err)
	}
	defer func() { _ = os.RemoveAll(work) }()

	if f.hasRef("refs/heads/" + branch) {
		f.runGit(work, "clone", "-q", "--branch", branch, f.bareDir, ".")
	} else {
		f.runGit(work, "init", "-q", "-b", branch, "--object-format=sha1", ".")
		f.runGit(work, "remote", "add", "origin", f.bareDir)
	}

	for rel, content := range files {
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.failf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			f.failf("write %s: %v", rel, err)
		}
	}

	f.runGit(work, "add", "-A")
	f.runGit(work, "-c", "user.name=seed", "-c", "user.email=seed@example.invalid", "commit", "-q", "-m", message)
	sha := strings.TrimSpace(f.runGit(work, "rev-parse", "HEAD"))
	f.runGit(work, "push", "-q", "origin", "refs/heads/"+branch)
	return sha
}

func (f *fakeForge) addPipeline(run fakeRun, jobs ...fakeJob) {
	f.mu.Lock()
	defer f.mu.Unlock()

	id := strconv.FormatInt(run.ID, 10)
	if run.WebURL == "" {
		run.WebURL = fmt.Sprintf("https://github.com/%s/actions/runs/%d", f.repoPath, run.ID)
	}
	if _, exists := f.runsByID[id]; !exists {
		f.runOrder = append(f.runOrder, id)
	}
	f.runsByID[id] = run

	for i := range jobs {
		if jobs[i].WebURL == "" {
			jobs[i].WebURL = fmt.Sprintf("https://github.com/%s/actions/runs/%d/job/%d", f.repoPath, run.ID, jobs[i].ID)
		}
		if jobs[i].LogStatus == 0 {
			jobs[i].LogStatus = http.StatusOK
		}
		f.jobsByID[strconv.FormatInt(jobs[i].ID, 10)] = jobs[i]
	}
	f.jobsByRun[id] = append([]fakeJob(nil), jobs...)
}

func (f *fakeForge) installRejectPushHook(reason string) {
	hookPath := filepath.Join(f.bareDir, "hooks", "pre-receive")
	script := fmt.Sprintf("#!/bin/sh\necho %q >&2\nexit 1\n", reason)
	if err := os.WriteFile(hookPath, []byte(script), 0o700); err != nil {
		f.failf("write hook: %v", err)
	}
}

func (f *fakeForge) setFailPRCreate(fail bool) {
	f.mu.Lock()
	f.failPRCreate = fail
	f.mu.Unlock()
}

func (f *fakeForge) hasRef(ref string) bool {
	cmd := exec.Command(f.gitPath, "show-ref", "--verify", "--quiet", ref)
	cmd.Dir = f.bareDir
	cmd.Env = cleanGitEnv(f.rootDir)
	return cmd.Run() == nil
}

func (f *fakeForge) readFileAtRef(ref, filePath string) (string, error) {
	return f.runGitAllowFail(f.bareDir, "show", ref+":"+filePath)
}

func (f *fakeForge) snapshotPRs() []recordedPR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedPR(nil), f.prs...)
}

func (f *fakeForge) counts() (repo, pipeline, jobs, logs, pushes, prs, merges int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.repoCalls, f.pipelineCalls, f.jobListCalls, f.logCalls, f.gitPushCalls, f.prCreateCalls, f.mergeCalls
}

func (f *fakeForge) handleAPI(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/merge") {
		f.mu.Lock()
		f.mergeCalls++
		f.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "merge forbidden"})
		return
	}

	prefix := "/repos/" + f.repoPath
	if r.URL.Path == prefix {
		f.mu.Lock()
		f.repoCalls++
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"id":             100,
			"full_name":      f.repoPath,
			"default_branch": f.defaultBranch,
			"private":        false,
			"html_url":       "https://github.com/" + f.repoPath,
		})
		return
	}

	rest, ok := strings.CutPrefix(r.URL.Path, prefix+"/")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}

	switch {
	case rest == "actions/workflows":
		f.serveWorkflows(w)
	case rest == "actions/runs":
		f.serveListRuns(w)
	case strings.HasPrefix(rest, "actions/runs/"):
		f.serveRunSubpath(w, strings.TrimPrefix(rest, "actions/runs/"))
	case strings.HasPrefix(rest, "actions/jobs/"):
		f.serveJobSubpath(w, strings.TrimPrefix(rest, "actions/jobs/"))
	case strings.HasPrefix(rest, "git/ref/"):
		f.serveRef(w, "refs/"+strings.TrimPrefix(rest, "git/ref/"))
	case strings.HasPrefix(rest, "git/commits/"):
		f.serveCommit(w, strings.TrimPrefix(rest, "git/commits/"))
	case strings.HasPrefix(rest, "git/trees/"):
		f.serveTree(w, strings.TrimPrefix(rest, "git/trees/"))
	case strings.HasPrefix(rest, "compare/"):
		f.serveCompare(w, strings.TrimPrefix(rest, "compare/"))
	case rest == "pulls":
		f.servePulls(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func (f *fakeForge) serveWorkflows(w http.ResponseWriter) {
	f.mu.Lock()
	items := make([]map[string]any, 0, len(f.workflows))
	for _, wf := range f.workflows {
		items = append(items, map[string]any{
			"id":    wf.ID,
			"name":  wf.Name,
			"path":  wf.Path,
			"state": "active",
		})
	}
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "workflows": items})
}

func (f *fakeForge) serveListRuns(w http.ResponseWriter) {
	f.mu.Lock()
	f.pipelineCalls++
	items := make([]map[string]any, 0, len(f.runOrder))
	for _, id := range f.runOrder {
		items = append(items, encodeRun(f.runsByID[id]))
	}
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "workflow_runs": items})
}

func (f *fakeForge) serveRunSubpath(w http.ResponseWriter, sub string) {
	if runID, ok := strings.CutSuffix(sub, "/jobs"); ok {
		f.mu.Lock()
		f.jobListCalls++
		jobs := append([]fakeJob(nil), f.jobsByRun[runID]...)
		f.mu.Unlock()
		items := make([]map[string]any, 0, len(jobs))
		for _, j := range jobs {
			items = append(items, map[string]any{
				"id":         j.ID,
				"run_id":     j.RunID,
				"name":       j.Name,
				"status":     j.Status,
				"conclusion": j.Conclusion,
				"html_url":   j.WebURL,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "jobs": items})
		return
	}

	f.mu.Lock()
	f.pipelineCalls++
	run, ok := f.runsByID[sub]
	f.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, encodeRun(run))
}

func (f *fakeForge) serveJobSubpath(w http.ResponseWriter, sub string) {
	jobID, ok := strings.CutSuffix(sub, "/logs")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}

	f.mu.Lock()
	f.logCalls++
	job, exists := f.jobsByID[jobID]
	f.mu.Unlock()
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(job.LogStatus)
	_, _ = io.WriteString(w, job.LogBody)
}

func (f *fakeForge) serveRef(w http.ResponseWriter, refName string) {
	sha, err := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", refName)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":    refName,
		"object": map[string]any{"type": "commit", "sha": strings.TrimSpace(sha)},
	})
}

func (f *fakeForge) serveCommit(w http.ResponseWriter, sha string) {
	out, err := f.runGitAllowFail(f.bareDir, "show", "-s",
		"--format=%H%x00%T%x00%P%x00%an%x00%ae%x00%aI%x00%cn%x00%ce%x00%cI%x00%B",
		sha+"^{commit}")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	parts := strings.SplitN(out, "\x00", 10)
	if len(parts) < 10 {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "bad commit"})
		return
	}
	var parents []map[string]string
	for p := range strings.FieldsSeq(parts[2]) {
		parents = append(parents, map[string]string{"sha": p})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sha":       parts[0],
		"tree":      map[string]string{"sha": parts[1]},
		"parents":   parents,
		"author":    map[string]string{"name": parts[3], "email": parts[4], "date": parts[5]},
		"committer": map[string]string{"name": parts[6], "email": parts[7], "date": parts[8]},
		"message":   parts[9],
	})
}

func (f *fakeForge) serveTree(w http.ResponseWriter, treeSHA string) {
	out, err := f.runGitAllowFail(f.bareDir, "ls-tree", "-l", treeSHA)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	items := make([]map[string]any, 0)
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 4 {
			continue
		}
		entry := map[string]any{"path": name, "mode": fields[0], "sha": fields[2]}
		if fields[3] != "-" {
			if sz, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
				entry["size"] = sz
			}
		}
		items = append(items, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tree": items, "truncated": false})
}

func (f *fakeForge) serveCompare(w http.ResponseWriter, spec string) {
	a, b, ok := strings.Cut(spec, "...")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	mb, err := f.runGitAllowFail(f.bareDir, "merge-base", a, b)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "no merge base"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"merge_base_commit": map[string]any{"sha": strings.TrimSpace(mb)},
	})
}

func (f *fakeForge) servePulls(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		prs := f.snapshotPRs()
		out := make([]map[string]any, 0, len(prs))
		for _, pr := range prs {
			out = append(out, encodeGitHubPR(pr))
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "bad json"})
			return
		}
		f.mu.Lock()
		f.prCreateCalls++
		fail := f.failPRCreate
		f.mu.Unlock()
		if fail {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "forge PR endpoint unavailable"})
			return
		}
		pr := f.recordPR(body)
		writeJSON(w, http.StatusCreated, encodeGitHubPR(pr))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeForge) recordPR(body map[string]any) recordedPR {
	f.mu.Lock()
	defer f.mu.Unlock()

	num := f.nextPRNumber
	f.nextPRNumber++
	title, _ := body["title"].(string)
	desc, _ := body["body"].(string)
	srcBranch, _ := body["head"].(string)
	tgtBranch, _ := body["base"].(string)
	draft, _ := body["draft"].(bool)

	headSHA, _ := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", "refs/heads/"+srcBranch)
	baseSHA, _ := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", "refs/heads/"+tgtBranch)

	pr := recordedPR{
		Number:       num,
		Title:        title,
		Description:  desc,
		SourceBranch: srcBranch,
		TargetBranch: tgtBranch,
		HeadCommit:   strings.TrimSpace(headSHA),
		BaseCommit:   strings.TrimSpace(baseSHA),
		Draft:        draft,
		State:        "open",
		WebURL:       fmt.Sprintf("https://github.com/%s/pull/%d", f.repoPath, num),
	}
	f.prs = append(f.prs, pr)
	return pr
}

func encodeRun(r fakeRun) map[string]any {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	return map[string]any{
		"id":            r.ID,
		"workflow_id":   r.WorkflowID,
		"name":          r.Name,
		"display_title": r.Title,
		"head_branch":   r.HeadBranch,
		"head_sha":      r.HeadSHA,
		"status":        r.Status,
		"conclusion":    r.Conclusion,
		"run_attempt":   r.Attempt,
		"html_url":      r.WebURL,
		"created_at":    now,
		"updated_at":    now,
	}
}

func encodeGitHubPR(pr recordedPR) map[string]any {
	now := time.Date(2026, 12, 19, 12, 5, 0, 0, time.UTC)
	return map[string]any{
		"id":         1000 + pr.Number,
		"number":     pr.Number,
		"title":      pr.Title,
		"body":       pr.Description,
		"state":      pr.State,
		"draft":      pr.Draft,
		"html_url":   pr.WebURL,
		"head":       map[string]any{"ref": pr.SourceBranch, "sha": pr.HeadCommit},
		"base":       map[string]any{"ref": pr.TargetBranch, "sha": pr.BaseCommit},
		"user":       map[string]any{"login": "forge-flows-bot"},
		"created_at": now,
		"updated_at": now,
	}
}

func (f *fakeForge) runGit(dir string, args ...string) string {
	if f.t != nil {
		f.t.Helper()
	}
	cmd := exec.Command(f.gitPath, args...)
	cmd.Dir = dir
	cmd.Env = cleanGitEnv(f.rootDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		f.failf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

func (f *fakeForge) runGitAllowFail(dir string, args ...string) (string, error) {
	cmd := exec.Command(f.gitPath, args...)
	cmd.Dir = dir
	cmd.Env = cleanGitEnv(f.rootDir)
	out, err := cmd.Output()
	return string(out), err
}

func (f *fakeForge) failf(format string, args ...any) {
	if f.t != nil {
		f.t.Fatalf(format, args...)
	}
	panic(fmt.Sprintf(format, args...))
}

func cleanGitEnv(home string) []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") && !strings.HasPrefix(entry, "HOME=") {
			env = append(env, entry)
		}
	}
	return append(env,
		"HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
