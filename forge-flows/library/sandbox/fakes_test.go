package sandbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type isolatedFakeConfig struct {
	name            string
	isolationClass  string
	isolationField  string
	omitIsolation   bool
	creatingPolls   int
	inspectState    environments.State
	inspectErr      error
	createErr       error
	deleteErr       error
	capabilities    *environments.Capabilities
	overrideHead    string
	workloadFail    bool
	extraHostSecret string
}

// isolatedFakeEnv wraps fakeprovider.Provider with per-sandbox root directories
// and scrubbed-env command execution so tests verify real Git bundle checkout,
// workspace separation and process isolation boundaries without a live vendor.
type isolatedFakeEnv struct {
	t        *testing.T
	root     string
	cfg      isolatedFakeConfig
	provider *fakeprovider.Provider

	mu           sync.Mutex
	roots        map[string]string
	inspectCount map[string]int
}

func newIsolatedFakeEnv(t *testing.T, cfg isolatedFakeConfig) *isolatedFakeEnv {
	t.Helper()
	if cfg.name == "" {
		cfg.name = "fakebox"
	}
	if !cfg.omitIsolation && cfg.isolationClass == "" && cfg.isolationField == "" {
		cfg.isolationClass = "container"
	}

	env := &isolatedFakeEnv{
		t:            t,
		root:         t.TempDir(),
		cfg:          cfg,
		roots:        make(map[string]string),
		inspectCount: make(map[string]int),
	}

	var base *fakeprovider.Provider
	base = fakeprovider.New(fakeprovider.Config{
		Name:         cfg.name,
		Capabilities: cfg.capabilities,
		OnCreate: func(ctx context.Context, req environments.ProvisionRequest) (environments.Instance, error) {
			if env.cfg.createErr != nil {
				return environments.Instance{}, env.cfg.createErr
			}
			handle := fmt.Sprintf("%s-%s", env.cfg.name, req.ResourceID[:8])
			sbRoot := filepath.Join(env.root, handle)
			if err := os.MkdirAll(filepath.Join(sbRoot, "tmp"), 0o700); err != nil {
				return environments.Instance{}, err
			}

			env.mu.Lock()
			env.roots[handle] = sbRoot
			env.mu.Unlock()

			return environments.Instance{
				Handle:  handle,
				Address: "sandbox.internal",
				State:   environments.StateRunning,
			}, nil
		},
		OnInspect: func(_ context.Context, handle string) (environments.ProviderInspection, error) {
			if env.cfg.inspectErr != nil {
				return environments.ProviderInspection{}, env.cfg.inspectErr
			}

			env.mu.Lock()
			_, exists := env.roots[handle]
			env.inspectCount[handle]++
			count := env.inspectCount[handle]
			env.mu.Unlock()
			if !exists {
				return environments.ProviderInspection{}, environments.ErrNotFound
			}

			state := environments.StateRunning
			if count <= env.cfg.creatingPolls {
				state = environments.StateCreating
			} else if env.cfg.inspectState != "" {
				state = env.cfg.inspectState
			}

			details := map[string]string{
				"vendor": env.cfg.name,
			}
			if !env.cfg.omitIsolation {
				if env.cfg.isolationClass != "" {
					details["class"] = env.cfg.isolationClass
				}
				if env.cfg.isolationField != "" {
					details["isolation"] = env.cfg.isolationField
				}
			}

			return environments.ProviderInspection{
				State:      state,
				Address:    "sandbox.internal",
				ObservedAt: time.Now().UTC(),
				Details:    details,
			}, nil
		},
		OnRunWorkload: func(ctx context.Context, handle string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			return env.runWorkload(ctx, handle, in)
		},
		OnDelete: func(_ context.Context, handle string) error {
			if env.cfg.deleteErr != nil {
				return env.cfg.deleteErr
			}

			env.mu.Lock()
			sbRoot, exists := env.roots[handle]
			if exists {
				delete(env.roots, handle)
			}
			env.mu.Unlock()
			if !exists {
				return environments.ErrNotFound
			}

			return os.RemoveAll(sbRoot)
		},
	})
	env.provider = base
	return env
}

func (e *isolatedFakeEnv) runWorkload(ctx context.Context, handle string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
	e.mu.Lock()
	sbRoot, exists := e.roots[handle]
	e.mu.Unlock()
	if !exists {
		return environments.WorkloadResult{}, environments.ErrNotFound
	}
	if e.cfg.workloadFail {
		return environments.WorkloadResult{
			ExitCode: 2,
			Stderr:   []byte("simulated sandbox command failure"),
		}, nil
	}

	workDir := sbRoot
	if in.WorkDir != "" {
		if filepath.IsAbs(in.WorkDir) {
			workDir = in.WorkDir
		} else {
			workDir = filepath.Join(sbRoot, in.WorkDir)
		}
	}

	for rel, content := range in.Files {
		dest := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return environments.WorkloadResult{}, err
		}
		if err := os.WriteFile(dest, content, 0o600); err != nil {
			return environments.WorkloadResult{}, err
		}
	}

	cmd := exec.CommandContext(ctx, in.Command[0], in.Command[1:]...)
	cmd.Dir = workDir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + sbRoot,
		"TMPDIR=" + filepath.Join(sbRoot, "tmp"),
		"SANDBOX_HANDLE=" + handle,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	for k, v := range in.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if len(in.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(in.Stdin)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	started := time.Now().UTC()
	err := cmd.Run()
	finished := time.Now().UTC()

	exitCode := 0
	if err != nil {
		if ctx.Err() != nil {
			return environments.WorkloadResult{}, ctx.Err()
		}
		var exitErr *exec.ExitError
		if ok := errorAsExit(err, &exitErr); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return environments.WorkloadResult{}, err
		}
	}

	outBytes := stdout.Bytes()
	if e.cfg.overrideHead != "" && bytes.Contains(outBytes, []byte("FORGE_FLOWS_HEAD=")) {
		lines := strings.Split(string(outBytes), "\n")
		for i, line := range lines {
			if strings.HasPrefix(line, "FORGE_FLOWS_HEAD=") {
				lines[i] = "FORGE_FLOWS_HEAD=" + e.cfg.overrideHead
			}
		}
		outBytes = []byte(strings.Join(lines, "\n"))
	}

	return environments.WorkloadResult{
		ExitCode:   exitCode,
		Stdout:     outBytes,
		Stderr:     stderr.Bytes(),
		StartedAt:  started,
		FinishedAt: finished,
	}, nil
}

func (e *isolatedFakeEnv) activeRoots() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.roots)
}

func (e *isolatedFakeEnv) inspectionsFor(handle string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inspectCount[handle]
}

func errorAsExit(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

type gitRepoFixture struct {
	dir     string
	commit1 string
	commit2 string
	commit3 string
}

func newGitRepoFixture(t *testing.T) gitRepoFixture {
	t.Helper()
	dir := t.TempDir()

	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "Forge Test")
	runGit(t, dir, "config", "user.email", "test@example.invalid")

	writeFixtureFile(t, dir, "app.txt", "v1\n")
	runGit(t, dir, "add", "app.txt")
	runGit(t, dir, "commit", "-q", "-m", "initial commit")
	c1 := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))

	writeFixtureFile(t, dir, "app.txt", "v2-broken-deploy\n")
	writeFixtureFile(t, dir, "deploy.yaml", "replicas: 0\n")
	runGit(t, dir, "add", "app.txt", "deploy.yaml")
	runGit(t, dir, "commit", "-q", "-m", "broken deploy config")
	c2 := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))

	writeFixtureFile(t, dir, "app.txt", "v3-later-commit\n")
	writeFixtureFile(t, dir, "unrelated.txt", "newer work on main\n")
	runGit(t, dir, "add", "app.txt", "unrelated.txt")
	runGit(t, dir, "commit", "-q", "-m", "later commit on main")
	c3 := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))

	return gitRepoFixture{
		dir:     dir,
		commit1: c1,
		commit2: c2,
		commit3: c3,
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func writeFixtureFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestBroker(t *testing.T, vendor string, p environments.Provider, now func() time.Time) *environments.Broker {
	t.Helper()
	broker, err := environments.New(context.Background(), environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{vendor: p},
		Now:       now,
	})
	if err != nil {
		t.Fatalf("environments.New: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	return broker
}

func sampleSandboxRequest(runID, vendor, commit string) stage.SandboxRequest {
	return stage.SandboxRequest{
		Run: stage.Run{
			ID:               runID,
			BlueprintID:      "deploy-failure-autofix",
			BlueprintVersion: blueprint.Version,
			Attempt:          1,
		},
		NodeID: "fix-sandbox",
		Config: blueprint.SandboxConfig{
			Vendor:     vendor,
			Segment:    "on_demand",
			Image:      "ghcr.io/r59q/forge-sandbox:latest",
			Checkout:   true,
			TTLMinutes: 30,
			Labels: map[string]string{
				"purpose": "autofix",
			},
		},
		Trigger: stage.TriggerContext{
			EventID:       "evt-" + runID,
			EventType:     "forge.pipeline.completed",
			Origin:        "published",
			Connection:    "gh-prod",
			Repository:    "acme/app",
			Branch:        "main",
			DefaultBranch: true,
			Commit:        commit,
		},
	}
}

type staticCreds struct {
	token string
}

func (c staticCreds) Token(context.Context) (string, error) {
	return c.token, nil
}

// newConnectedCheckoutFixture serves a bare clone of repo over git-http-backend
// behind a bearer-authenticated fake forge-connector proxy and wires it to
// checkouts.Manager via sandbox.ResolveFromConnector.
func newConnectedCheckoutFixture(
	t *testing.T,
	repo gitRepoFixture,
	connID string,
	repoPath string,
	secretToken string,
	allowAnySHA bool,
) (*checkouts.Manager, *sandbox.CheckoutsSource) {
	t.Helper()

	remoteRoot := t.TempDir()
	barePath := filepath.Join(remoteRoot, filepath.FromSlash(repoPath)+".git")
	runGit(t, remoteRoot, "clone", "--bare", "--quiet", repo.dir, barePath)
	if allowAnySHA {
		runGit(t, barePath, "config", "uploadpack.allowAnySHA1InWant", "true")
	}

	execPath := strings.TrimSpace(runGit(t, repo.dir, "--exec-path"))
	gitBackend := &cgi.Handler{
		Path: filepath.Join(execPath, "git-http-backend"),
		Env: []string{
			"GIT_PROJECT_ROOT=" + remoteRoot,
			"GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		},
	}

	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/connections" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]string{{
					"id":     connID,
					"name":   "Prod GitHub",
					"kind":   string(forgeauth.GitHub),
					"status": "ok",
				}},
			})
			return
		}

		gitPrefix := "/g/" + connID
		if strings.HasPrefix(r.URL.Path, gitPrefix+"/") {
			clone := r.Clone(r.Context())
			clone.URL.Path = strings.TrimPrefix(r.URL.Path, gitPrefix)
			gitBackend.ServeHTTP(w, clone)
			return
		}

		http.NotFound(w, r)
	}))
	t.Cleanup(proxyServer.Close)

	connClient, err := connector.New(connector.Config{
		URL:         proxyServer.URL,
		Credentials: staticCreds{token: secretToken},
		HTTPClient:  proxyServer.Client(),
	})
	if err != nil {
		t.Fatalf("connector.New: %v", err)
	}

	mgr, err := checkouts.New(context.Background(), t.TempDir(), &checkouts.MemoryStore{}, sandbox.ResolveFromConnector(connClient))
	if err != nil {
		t.Fatalf("checkouts.New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	src, err := sandbox.NewCheckoutsSource(mgr)
	if err != nil {
		t.Fatalf("NewCheckoutsSource: %v", err)
	}

	return mgr, src
}
