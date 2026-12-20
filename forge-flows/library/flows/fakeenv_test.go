package flows_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-flows/library/flows"
)

// fakeSandboxEnv wires a real environments.Broker backed only by a fake
// external compute vendor (registered under "daytona" to match the shared #317
// blueprint fixture) and a real checkouts.Manager fetching from the fake Git
// smart HTTP server.
type fakeSandboxEnv struct {
	broker    *environments.Broker
	checkouts *checkouts.Manager
	baseDir   string

	mu        sync.Mutex
	dirsByID  map[string]string
	created   int
	deleted   int
	workloads int
}

func newFakeSandboxEnv(t testing.TB, ctx context.Context, sources flows.SourceProvider) *fakeSandboxEnv {
	t.Helper()
	env, cleanup := newFakeSandboxEnvRaw(ctx, sources)
	t.Cleanup(cleanup)
	return env
}

func newFakeSandboxEnvRaw(ctx context.Context, sources flows.SourceProvider) (*fakeSandboxEnv, func()) {
	root, err := os.MkdirTemp("", "forge-flows-e2e-sbx-*")
	if err != nil {
		panic(err)
	}
	sbxBase := filepath.Join(root, "sandboxes")
	checkoutsRoot := filepath.Join(root, "checkouts")
	if err := os.MkdirAll(sbxBase, 0o700); err != nil {
		_ = os.RemoveAll(root)
		panic(err)
	}

	env := &fakeSandboxEnv{
		baseDir:  sbxBase,
		dirsByID: make(map[string]string),
	}

	provider := fakeprovider.New(fakeprovider.Config{
		Name: "daytona",
		OnCreate: func(_ context.Context, _ environments.ProvisionRequest) (environments.Instance, error) {
			env.mu.Lock()
			env.created++
			n := env.created
			id := "sbx-" + strconvItoa(n)
			dir := filepath.Join(sbxBase, id)
			env.dirsByID[id] = dir
			env.mu.Unlock()

			if err := os.MkdirAll(dir, 0o700); err != nil {
				return environments.Instance{}, err
			}
			return environments.Instance{
				Handle: id,
				State:  environments.StateRunning,
			}, nil
		},
		OnInspect: func(_ context.Context, _ string) (environments.ProviderInspection, error) {
			return environments.ProviderInspection{
				State:      environments.StateRunning,
				ObservedAt: time.Now().UTC(),
				Details:    map[string]string{"class": "container"},
			}, nil
		},
		OnRunWorkload: func(ctx context.Context, vendorID string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			env.mu.Lock()
			dir := env.dirsByID[vendorID]
			env.workloads++
			env.mu.Unlock()
			if dir == "" {
				return environments.WorkloadResult{}, environments.ErrNotFound
			}

			for rel, data := range in.Files {
				dest := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
					return environments.WorkloadResult{}, err
				}
				if err := os.WriteFile(dest, data, 0o600); err != nil {
					return environments.WorkloadResult{}, err
				}
			}

			cmd := exec.CommandContext(ctx, in.Command[0], in.Command[1:]...)
			cmd.Dir = dir
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"HOME=" + dir,
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			exitCode := 0
			if err != nil {
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					exitCode = ee.ExitCode()
				} else {
					return environments.WorkloadResult{}, err
				}
			}
			return environments.WorkloadResult{
				ExitCode: exitCode,
				Stdout:   stdout.Bytes(),
				Stderr:   stderr.Bytes(),
			}, nil
		},
		OnDelete: func(_ context.Context, vendorID string) error {
			env.mu.Lock()
			dir := env.dirsByID[vendorID]
			delete(env.dirsByID, vendorID)
			env.deleted++
			env.mu.Unlock()
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
			return nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{"daytona": provider},
	})
	if err != nil {
		_ = os.RemoveAll(root)
		panic(err)
	}

	coMgr, err := checkouts.New(ctx, checkoutsRoot, &checkouts.MemoryStore{}, flows.ResolveGitFromSources(sources))
	if err != nil {
		_ = broker.Close()
		_ = os.RemoveAll(root)
		panic(err)
	}

	env.broker = broker
	env.checkouts = coMgr

	cleanup := func() {
		_ = broker.Close()
		_ = os.RemoveAll(root)
	}

	return env, cleanup
}

func (e *fakeSandboxEnv) stats() (created, deleted, active, workloads int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.created, e.deleted, len(e.dirsByID), e.workloads
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
