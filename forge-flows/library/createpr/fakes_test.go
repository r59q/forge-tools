package createpr_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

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

type fakeForge struct {
	t          testing.TB
	kind       forgeauth.Kind
	repoPath   string
	defaultRef string
	rootDir    string
	bareDir    string
	gitPath    string
	apiServer  *httptest.Server
	gitServer  *httptest.Server
	cleanups   []func()

	mu            sync.Mutex
	prs           []recordedPR
	nextPRNumber  int64
	prCreateCalls int
	prListCalls   int
	mergeCalls    int
	gitPushCalls  int

	gitHook      func(w http.ResponseWriter, r *http.Request, next http.Handler)
	prCreateHook func(w http.ResponseWriter, r *http.Request, body map[string]any, create func() recordedPR) bool
}

func newFakeForge(t testing.TB, kind forgeauth.Kind, repoPath, defaultBranch string) *fakeForge {
	t.Helper()
	f, cleanup := newFakeForgeRaw(t, kind, repoPath, defaultBranch)
	t.Cleanup(cleanup)
	return f
}

func newFakeForgeRaw(t testing.TB, kind forgeauth.Kind, repoPath, defaultBranch string) (*fakeForge, func()) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		if t != nil {
			t.Skip("git not on PATH")
		}
		panic("git not on PATH")
	}

	root, err := os.MkdirTemp("", "forge-flows-createpr-*")
	if err != nil {
		panic(err)
	}
	bareDir := filepath.Join(root, filepath.FromSlash(repoPath)+".git")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		_ = os.RemoveAll(root)
		panic(err)
	}

	f := &fakeForge{
		t:            t,
		kind:         kind,
		repoPath:     repoPath,
		defaultRef:   defaultBranch,
		rootDir:      root,
		bareDir:      bareDir,
		gitPath:      gitPath,
		nextPRNumber: 1,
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

	f.seedInitialFiles(map[string]string{
		"README.md":         "# app\n",
		"cmd/app/main.go":   "package main\n\nfunc main() {}\n",
		"scripts/deploy.sh": "#!/bin/sh\necho deploy\n",
	})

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
		f.mu.Lock()
		hook := f.gitHook
		f.mu.Unlock()
		if hook != nil {
			hook(w, r, cgiBackend)
			return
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

func (f *fakeForge) mkTempDir() string {
	if f.t != nil {
		return f.t.TempDir()
	}
	dir, err := os.MkdirTemp(f.rootDir, "work-*")
	if err != nil {
		panic(err)
	}
	return dir
}

func (f *fakeForge) failf(format string, args ...any) {
	if f.t != nil {
		f.t.Fatalf(format, args...)
	}
	panic(fmt.Sprintf(format, args...))
}

func (f *fakeForge) source(connID string, withGit bool) createpr.Source {
	src := createpr.Source{
		ID: connID,
		Session: &forgeauth.Session{
			Kind:    f.kind,
			BaseURL: f.apiServer.URL,
			Client:  f.apiServer.Client(),
		},
	}
	if withGit {
		src.Git = &forgeauth.GitRemote{
			BaseURL: f.gitServer.URL,
			Client:  f.gitServer.Client(),
		}
	}

	return src
}

func (f *fakeForge) baseCommit() string {
	return f.revParse("refs/heads/" + f.defaultRef)
}

func (f *fakeForge) revParse(ref string) string {
	return strings.TrimSpace(f.runGit(f.bareDir, "rev-parse", "--verify", ref))
}

func (f *fakeForge) hasRef(ref string) bool {
	cmd := exec.Command(f.gitPath, "show-ref", "--verify", "--quiet", ref)
	cmd.Dir = f.bareDir
	cmd.Env = cleanGitEnv(f.rootDir)
	return cmd.Run() == nil
}

func (f *fakeForge) createBranch(name, sha string) {
	f.runGit(f.bareDir, "update-ref", "refs/heads/"+name, sha)
}

func (f *fakeForge) commitOnBare(parent, message string, files map[string]string) string {
	work := f.t.TempDir()
	f.runGit(work, "clone", "-q", f.bareDir, ".")
	f.runGit(work, "checkout", "-q", "--detach", parent)
	for rel, content := range files {
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	f.runGit(work, "add", "-A")
	f.runGit(work, "-c", "user.name=tester", "-c", "user.email=tester@example.com", "commit", "-q", "--allow-empty", "-m", message)
	sha := strings.TrimSpace(f.runGit(work, "rev-parse", "HEAD"))
	f.runGit(work, "push", "-q", "origin", sha+":refs/internal/seed-"+sha[:8])
	f.runGit(f.bareDir, "update-ref", "-d", "refs/internal/seed-"+sha[:8])
	return sha
}

func (f *fakeForge) cloneSandbox(baseSHA string) string {
	work := f.t.TempDir()
	f.runGit(work, "clone", "-q", f.bareDir, ".")
	f.runGit(work, "remote", "remove", "origin")
	f.runGit(work, "checkout", "-q", "--detach", baseSHA)
	return work
}

func (f *fakeForge) installRejectHook(reason string) {
	hookPath := filepath.Join(f.bareDir, "hooks", "pre-receive")
	script := fmt.Sprintf("#!/bin/sh\necho %q >&2\nexit 1\n", reason)
	if err := os.WriteFile(hookPath, []byte(script), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeForge) seedInitialFiles(files map[string]string) {
	work := f.mkTempDir()
	f.runGit(work, "init", "-q", "-b", f.defaultRef, "--object-format=sha1", ".")
	for rel, content := range files {
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.failf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			f.failf("write: %v", err)
		}
	}
	f.runGit(work, "add", "-A")
	f.runGit(work, "-c", "user.name=seed", "-c", "user.email=seed@example.com", "commit", "-q", "-m", "initial commit")
	f.runGit(work, "remote", "add", "origin", f.bareDir)
	f.runGit(work, "push", "-q", "origin", "refs/heads/"+f.defaultRef)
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

func (f *fakeForge) handleAPI(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/merge") {
		f.mu.Lock()
		f.mergeCalls++
		f.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "merge forbidden"})
		return
	}

	switch f.kind {
	case forgeauth.GitHub:
		f.handleGitHub(w, r)
	case forgeauth.GitLab:
		f.handleGitLab(w, r)
	case forgeauth.Forgejo:
		f.handleForgejo(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeForge) handleGitHub(w http.ResponseWriter, r *http.Request) {
	prefix := "/repos/" + f.repoPath
	if r.URL.Path == prefix {
		writeJSON(w, http.StatusOK, map[string]any{"default_branch": f.defaultRef})
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, prefix+"/")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}

	switch {
	case strings.HasPrefix(rest, "git/ref/"):
		refName := "refs/" + strings.TrimPrefix(rest, "git/ref/")
		f.serveGitHubRef(w, refName)
	case strings.HasPrefix(rest, "git/commits/"):
		sha := strings.TrimPrefix(rest, "git/commits/")
		f.serveGitHubCommit(w, sha)
	case strings.HasPrefix(rest, "git/trees/"):
		treeSHA := strings.TrimPrefix(rest, "git/trees/")
		f.serveTree(w, treeSHA, false)
	case strings.HasPrefix(rest, "compare/"):
		spec := strings.TrimPrefix(rest, "compare/")
		a, b, ok := strings.Cut(spec, "...")
		if !ok {
			http.NotFound(w, r)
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
	case rest == "pulls":
		f.handleProposals(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func (f *fakeForge) handleForgejo(w http.ResponseWriter, r *http.Request) {
	prefix := "/repos/" + f.repoPath
	if r.URL.Path == prefix {
		writeJSON(w, http.StatusOK, map[string]any{"default_branch": f.defaultRef, "empty": false})
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, prefix+"/")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}

	switch {
	case strings.HasPrefix(rest, "git/refs/"):
		refName := "refs/" + strings.TrimPrefix(rest, "git/refs/")
		sha, err := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", refName)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, []map[string]any{{
			"ref":    refName,
			"object": map[string]any{"type": "commit", "sha": strings.TrimSpace(sha)},
		}})
	case strings.HasPrefix(rest, "git/commits/"):
		sha := strings.TrimPrefix(rest, "git/commits/")
		f.serveForgejoCommit(w, sha)
	case strings.HasPrefix(rest, "git/trees/"):
		treeSHA := strings.TrimPrefix(rest, "git/trees/")
		f.serveTree(w, treeSHA, true)
	case rest == "pulls":
		f.handleProposals(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func (f *fakeForge) handleGitLab(w http.ResponseWriter, r *http.Request) {
	escaped := url.PathEscape(f.repoPath)
	rawPath := r.URL.EscapedPath()
	prefix := "/projects/" + escaped
	if rawPath == prefix {
		writeJSON(w, http.StatusOK, map[string]any{"default_branch": f.defaultRef})
		return
	}
	rest, ok := strings.CutPrefix(rawPath, prefix+"/")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "404 Project Not Found"})
		return
	}

	switch {
	case strings.HasPrefix(rest, "repository/branches/"):
		branchEnc := strings.TrimPrefix(rest, "repository/branches/")
		branchName, _ := url.PathUnescape(branchEnc)
		sha, err := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", "refs/heads/"+branchName)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "404 Branch Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"name":   branchName,
			"commit": map[string]any{"id": strings.TrimSpace(sha)},
		})
	case strings.HasPrefix(rest, "repository/commits/"):
		sha := strings.TrimPrefix(rest, "repository/commits/")
		f.serveGitLabCommit(w, sha)
	case rest == "repository/tree":
		f.serveGitLabTree(w, r.URL.Query().Get("ref"), r.URL.Query().Get("path"))
	case rest == "repository/merge_base":
		refs := r.URL.Query()["refs[]"]
		if len(refs) != 2 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "bad refs"})
			return
		}
		mb, err := f.runGitAllowFail(f.bareDir, "merge-base", refs[0], refs[1])
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "no merge base"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": strings.TrimSpace(mb)})
	case rest == "merge_requests":
		f.handleProposals(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func (f *fakeForge) serveGitHubRef(w http.ResponseWriter, refName string) {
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

type gitCommitMeta struct {
	sha          string
	tree         string
	parents      []string
	authorName   string
	authorEmail  string
	authorDate   string
	committer    string
	committerEm  string
	commitDate   string
	commitMsgRaw string
}

func (f *fakeForge) readCommitMeta(rev string) (gitCommitMeta, bool) {
	out, err := f.runGitAllowFail(f.bareDir, "show", "-s",
		"--format=%H%x00%T%x00%P%x00%an%x00%ae%x00%aI%x00%cn%x00%ce%x00%cI%x00%B",
		rev+"^{commit}")
	if err != nil {
		return gitCommitMeta{}, false
	}
	parts := strings.SplitN(out, "\x00", 10)
	if len(parts) < 10 {
		return gitCommitMeta{}, false
	}
	var parents []string
	if strings.TrimSpace(parts[2]) != "" {
		parents = strings.Fields(parts[2])
	}
	return gitCommitMeta{
		sha:          parts[0],
		tree:         parts[1],
		parents:      parents,
		authorName:   parts[3],
		authorEmail:  parts[4],
		authorDate:   parts[5],
		committer:    parts[6],
		committerEm:  parts[7],
		commitDate:   parts[8],
		commitMsgRaw: parts[9],
	}, true
}

func (f *fakeForge) serveGitHubCommit(w http.ResponseWriter, sha string) {
	cm, ok := f.readCommitMeta(sha)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	parents := make([]map[string]string, len(cm.parents))
	for i, p := range cm.parents {
		parents[i] = map[string]string{"sha": p}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sha":       cm.sha,
		"tree":      map[string]string{"sha": cm.tree},
		"parents":   parents,
		"author":    map[string]string{"name": cm.authorName, "email": cm.authorEmail, "date": cm.authorDate},
		"committer": map[string]string{"name": cm.committer, "email": cm.committerEm, "date": cm.commitDate},
		"message":   cm.commitMsgRaw,
	})
}

func (f *fakeForge) serveForgejoCommit(w http.ResponseWriter, sha string) {
	cm, ok := f.readCommitMeta(sha)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	parents := make([]map[string]string, len(cm.parents))
	for i, p := range cm.parents {
		parents[i] = map[string]string{"sha": p}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sha": cm.sha,
		"commit": map[string]any{
			"tree":      map[string]string{"sha": cm.tree},
			"author":    map[string]string{"name": cm.authorName, "email": cm.authorEmail, "date": cm.authorDate},
			"committer": map[string]string{"name": cm.committer, "email": cm.committerEm, "date": cm.commitDate},
			"message":   cm.commitMsgRaw,
		},
		"parents": parents,
	})
}

func (f *fakeForge) serveGitLabCommit(w http.ResponseWriter, sha string) {
	cm, ok := f.readCommitMeta(sha)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	parents := cm.parents
	if parents == nil {
		parents = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              cm.sha,
		"parent_ids":      parents,
		"author_name":     cm.authorName,
		"author_email":    cm.authorEmail,
		"authored_date":   cm.authorDate,
		"committer_name":  cm.committer,
		"committer_email": cm.committerEm,
		"committed_date":  cm.commitDate,
		"message":         cm.commitMsgRaw,
	})
}

func (f *fakeForge) serveTree(w http.ResponseWriter, treeSHA string, includeTotal bool) {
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
		entry := map[string]any{
			"path": name,
			"mode": fields[0],
			"sha":  fields[2],
		}
		if fields[3] != "-" {
			if sz, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
				entry["size"] = sz
			}
		}
		items = append(items, entry)
	}
	resp := map[string]any{"tree": items, "truncated": false}
	if includeTotal {
		resp["total_count"] = len(items)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (f *fakeForge) serveGitLabTree(w http.ResponseWriter, ref, dirPath string) {
	spec := ref
	if dirPath != "" {
		spec += ":" + dirPath
	}
	out, err := f.runGitAllowFail(f.bareDir, "ls-tree", spec)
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
		if len(fields) < 3 {
			continue
		}
		fullPath := name
		if dirPath != "" {
			fullPath = dirPath + "/" + name
		}
		items = append(items, map[string]any{
			"id":   fields[2],
			"name": name,
			"type": fields[1],
			"path": fullPath,
			"mode": fields[0],
		})
	}
	writeJSON(w, http.StatusOK, items)
}

func (f *fakeForge) handleProposals(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		f.mu.Lock()
		f.prListCalls++
		prs := append([]recordedPR(nil), f.prs...)
		f.mu.Unlock()
		out := make([]map[string]any, 0, len(prs))
		for _, pr := range prs {
			out = append(out, f.encodeProposal(pr))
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
		hook := f.prCreateHook
		f.mu.Unlock()

		createFn := func() recordedPR {
			return f.createProposalLocked(body)
		}
		if hook != nil && hook(w, r, body, createFn) {
			return
		}
		pr := createFn()
		writeJSON(w, http.StatusCreated, f.encodeProposal(pr))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeForge) createProposalLocked(body map[string]any) recordedPR {
	f.mu.Lock()
	defer f.mu.Unlock()

	num := f.nextPRNumber
	f.nextPRNumber++

	title, _ := body["title"].(string)
	desc, _ := body["body"].(string)
	srcBranch, _ := body["head"].(string)
	tgtBranch, _ := body["base"].(string)
	draft, _ := body["draft"].(bool)
	if f.kind == forgeauth.GitLab {
		desc, _ = body["description"].(string)
		srcBranch, _ = body["source_branch"].(string)
		tgtBranch, _ = body["target_branch"].(string)
		draft = strings.HasPrefix(title, "Draft: ")
	}
	if f.kind == forgeauth.Forgejo {
		draft = strings.HasPrefix(title, "WIP: ") || strings.HasPrefix(title, "Draft: ")
	}

	headSHA, _ := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", "refs/heads/"+srcBranch)
	baseSHA, _ := f.runGitAllowFail(f.bareDir, "rev-parse", "--verify", "refs/heads/"+tgtBranch)

	webURL := fmt.Sprintf("https://forge.example/%s/pull/%d", f.repoPath, num)
	if f.kind == forgeauth.GitLab {
		webURL = fmt.Sprintf("https://forge.example/%s/-/merge_requests/%d", f.repoPath, num)
	}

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
		WebURL:       webURL,
	}
	f.prs = append(f.prs, pr)
	return pr
}

func (f *fakeForge) encodeProposal(pr recordedPR) map[string]any {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if f.kind == forgeauth.GitLab {
		state := pr.State
		if state == "open" {
			state = "opened"
		}
		return map[string]any{
			"id":                1000 + pr.Number,
			"iid":               pr.Number,
			"title":             pr.Title,
			"description":       pr.Description,
			"state":             state,
			"draft":             pr.Draft,
			"source_branch":     pr.SourceBranch,
			"target_branch":     pr.TargetBranch,
			"sha":               pr.HeadCommit,
			"diff_refs":         map[string]any{"head_sha": pr.HeadCommit, "start_sha": pr.BaseCommit},
			"source_project_id": 42,
			"target_project_id": 42,
			"web_url":           pr.WebURL,
			"author":            map[string]any{"username": "bot"},
			"created_at":        now,
			"updated_at":        now,
		}
	}

	head := map[string]any{
		"ref":  pr.SourceBranch,
		"sha":  pr.HeadCommit,
		"repo": map[string]any{"full_name": f.repoPath},
	}
	if f.kind == forgeauth.Forgejo {
		head["label"] = pr.SourceBranch
	}
	return map[string]any{
		"id":         1000 + pr.Number,
		"number":     pr.Number,
		"title":      pr.Title,
		"body":       pr.Description,
		"state":      pr.State,
		"draft":      pr.Draft,
		"head":       head,
		"base":       map[string]any{"ref": pr.TargetBranch, "sha": pr.BaseCommit, "repo": map[string]any{"full_name": f.repoPath}},
		"html_url":   pr.WebURL,
		"user":       map[string]any{"login": "bot"},
		"created_at": now,
		"updated_at": now,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type fakeWorkloadBroker struct {
	mu              sync.Mutex
	calls           int
	forceTruncate   bool
	forceErr        error
	forceExitCode   int
	forceExitStderr string
}

func (b *fakeWorkloadBroker) RunWorkload(ctx context.Context, _ string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
	b.mu.Lock()
	b.calls++
	trunc := b.forceTruncate
	ferr := b.forceErr
	fexit := b.forceExitCode
	fstderr := b.forceExitStderr
	b.mu.Unlock()

	if ferr != nil {
		return environments.WorkloadResult{}, ferr
	}
	if fexit != 0 {
		return environments.WorkloadResult{ExitCode: fexit, Stderr: []byte(fstderr)}, nil
	}
	if trunc {
		return environments.WorkloadResult{ExitCode: 0, Stdout: []byte("partial"), StdoutTruncated: true}, nil
	}

	cmd := exec.CommandContext(ctx, in.Command[0], in.Command[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return environments.WorkloadResult{}, err
		}
	}

	return environments.WorkloadResult{
		ExitCode: exitCode,
		Stdout:   stdout.Bytes(),
		Stderr:   stderr.Bytes(),
	}, nil
}

type fakeAgentTree struct {
	root    agent.Agent
	members []agent.Agent
	getErr  error
}

func (t *fakeAgentTree) Get(_ context.Context, id string) (agent.Agent, error) {
	if t.getErr != nil {
		return agent.Agent{}, t.getErr
	}
	if t.root.ID == id {
		return t.root, nil
	}
	return agent.Agent{}, agent.ErrNotFound
}

func (t *fakeAgentTree) List(_ context.Context, _ agent.Filter) ([]agent.Agent, error) {
	return append([]agent.Agent(nil), t.members...), nil
}

func baseRunAndTrigger(connID, repo, branch, commit string) (stage.Run, *stage.TriggerContext) {
	started := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	run := stage.Run{
		ID:          "run-42",
		BlueprintID: "deploy-failure-autofix",
		Attempt:     1,
		StartedAt:   started,
	}
	trig := &stage.TriggerContext{
		EventID:       "evt-9001",
		EventType:     "forge.pipeline.completed",
		Origin:        "webhook",
		Connection:    connID,
		Repository:    repo,
		Branch:        branch,
		DefaultBranch: true,
		Commit:        commit,
		OccurredAt:    started,
		Pipeline: &stage.PipelineContext{
			ID:     "9001",
			Name:   "deploy",
			Phase:  "finished",
			Result: "failure",
			WebURL: "https://forge.example/" + repo + "/actions/runs/9001",
		},
		Evidence: []stage.Evidence{{
			ID:         "job-1",
			Kind:       stage.EvidenceLog,
			Title:      "Failed deploy job log",
			SourceNode: "deploy-failure",
			SourcePort: "context",
			Commit:     commit,
			Summary:    "\x1b[31mERROR:\x1b[0m missing flag\u202e\nexit 1",
			URI:        "https://forge.example/" + repo + "/jobs/1",
		}},
	}
	return run, trig
}
