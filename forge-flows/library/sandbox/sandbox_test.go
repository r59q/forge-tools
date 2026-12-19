package sandbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func TestPrepareExactTriggeredRevisionAndCredentialHygiene(t *testing.T) {
	t.Setenv("FORGE_HOST_SECRET", "super-secret-host-token-999")

	repo := newGitRepoFixture(t)
	fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{name: "daytona-fake", isolationClass: "container"})
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	broker := newTestBroker(t, "daytona-fake", fakeEnv.provider, func() time.Time { return fixedNow })

	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	prov, err := sandbox.New(sandbox.Options{
		Broker:    broker,
		Revisions: src,
		Now:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}

	// Trigger on older commit2 (main is already at commit3).
	req := sampleSandboxRequest("run-exact-1", "daytona-fake", repo.commit2)
	ref, err := prov.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	if ref.ID == "" || ref.Vendor != "daytona-fake" || ref.Segment != "on_demand" {
		t.Fatalf("unexpected ref identity: %+v", ref)
	}
	if ref.Repository != "acme/app" || ref.BaseBranch != "main" || ref.BaseCommit != repo.commit2 {
		t.Fatalf("unexpected ref revision details: %+v", ref)
	}
	if ref.WorkDir == "" {
		t.Fatal("expected non-empty WorkDir")
	}
	if ref.ExpiresAt == nil || !ref.ExpiresAt.Equal(fixedNow.Add(30*time.Minute)) {
		t.Fatalf("ExpiresAt = %v, want %v", ref.ExpiresAt, fixedNow.Add(30*time.Minute))
	}
	if ref.Labels[sandbox.LabelIsolation] != string(sandbox.IsolationContainer) {
		t.Fatalf("isolation label = %q, want %q", ref.Labels[sandbox.LabelIsolation], sandbox.IsolationContainer)
	}

	// Confirm SandboxRef exposes no credentials, tokens or host repo paths.
	rawRef, err := json.Marshal(ref)
	if err != nil {
		t.Fatalf("marshal SandboxRef: %v", err)
	}
	for _, forbidden := range []string{"super-secret-host-token-999", repo.dir, "Bearer", "://"} {
		if strings.Contains(string(rawRef), forbidden) {
			t.Fatalf("SandboxRef leaked %q: %s", forbidden, string(rawRef))
		}
	}

	// Test consumer verifies exact commit2, no remotes, no host secret, and commits a fix.
	checkRes, err := broker.RunWorkload(context.Background(), ref.ID, environments.WorkloadInput{
		WorkDir: ref.WorkDir,
		Command: []string{
			"sh", "-c",
			`set -eu
			printf 'HEAD=%s\n' "$(git rev-parse HEAD)"
			printf 'APP=%s\n' "$(cat app.txt)"
			printf 'REMOTES=%s\n' "$(git remote -v)"
			printf 'HOST_SECRET=%s\n' "${FORGE_HOST_SECRET:-}"`,
		},
	})
	if err != nil || checkRes.ExitCode != 0 {
		t.Fatalf("inspect workload failed: err=%v exit=%d stderr=%s", err, checkRes.ExitCode, checkRes.Stderr)
	}
	out := string(checkRes.Stdout)
	if !strings.Contains(out, "HEAD="+repo.commit2) {
		t.Fatalf("sandbox HEAD mismatch, got:\n%s", out)
	}
	if !strings.Contains(out, "APP=v2-broken-deploy") {
		t.Fatalf("expected commit2 file content, got:\n%s", out)
	}
	if !strings.Contains(out, "REMOTES=\n") {
		t.Fatalf("expected no git remotes inside sandbox, got:\n%s", out)
	}
	if !strings.Contains(out, "HOST_SECRET=\n") {
		t.Fatalf("host secret leaked into sandbox process:\n%s", out)
	}

	// Consumer applies a fix commit inside the sandbox; source repo must stay untouched.
	fixRes, err := broker.RunWorkload(context.Background(), ref.ID, environments.WorkloadInput{
		WorkDir: ref.WorkDir,
		Command: []string{
			"sh", "-c",
			`set -eu
			git config user.name "Fix Agent"
			git config user.email "agent@example.invalid"
			git checkout -q -b flow/fix-deploy
			printf 'replicas: 2\n' > deploy.yaml
			git add deploy.yaml
			git commit -q -m "fix deploy replicas"
			git rev-parse HEAD`,
		},
	})
	if err != nil || fixRes.ExitCode != 0 {
		t.Fatalf("fix commit workload failed: err=%v exit=%d stderr=%s", err, fixRes.ExitCode, fixRes.Stderr)
	}
	fixCommit := strings.TrimSpace(string(fixRes.Stdout))
	if fixCommit == "" || fixCommit == repo.commit2 {
		t.Fatalf("expected new fix commit, got %q", fixCommit)
	}

	// Source repository must remain completely untouched at commit3.
	if got := strings.TrimSpace(runGit(t, repo.dir, "rev-parse", "HEAD")); got != repo.commit3 {
		t.Fatalf("source repo HEAD changed to %s, want %s", got, repo.commit3)
	}
	if got := strings.TrimSpace(runGit(t, repo.dir, "status", "--porcelain")); got != "" {
		t.Fatalf("source repo became dirty: %s", got)
	}

	// Handle remains valid and fix remains readable until Release is called.
	if _, active := prov.Active(ref.ID); !active {
		t.Fatal("expected sandbox handle to stay active until Release")
	}
	verifyFix, err := broker.RunWorkload(context.Background(), ref.ID, environments.WorkloadInput{
		WorkDir: ref.WorkDir,
		Command: []string{"git", "show", "--stat", fixCommit},
	})
	if err != nil || verifyFix.ExitCode != 0 || !strings.Contains(string(verifyFix.Stdout), "deploy.yaml") {
		t.Fatalf("fix not readable before release: err=%v exit=%d out=%s", err, verifyFix.ExitCode, verifyFix.Stdout)
	}

	// Release deletes the sandbox and is idempotent.
	if err := prov.Release(context.Background(), req.Run, ref); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := prov.Release(context.Background(), req.Run, ref); err != nil {
		t.Fatalf("second Release should be idempotent: %v", err)
	}
	if prov.ActiveCount() != 0 || fakeEnv.activeRoots() != 0 {
		t.Fatalf("sandbox leaked after release: active=%d roots=%d", prov.ActiveCount(), fakeEnv.activeRoots())
	}
	if _, err := broker.Get(context.Background(), ref.ID); !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("broker.Get after release = %v, want ErrNotFound", err)
	}
}

func TestProcessIsolationBoundary(t *testing.T) {
	repo := newGitRepoFixture(t)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	cases := []struct {
		name     string
		envCfg   isolatedFakeConfig
		required sandbox.IsolationLevel
		wantErr  error
	}{
		{
			name:    "undeclared isolation rejected",
			envCfg:  isolatedFakeConfig{omitIsolation: true},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:    "detached checkout alone rejected",
			envCfg:  isolatedFakeConfig{isolationField: "detached"},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:    "worktree isolation rejected",
			envCfg:  isolatedFakeConfig{isolationField: "worktree"},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:    "host process execution rejected",
			envCfg:  isolatedFakeConfig{isolationField: "host"},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:    "none isolation rejected",
			envCfg:  isolatedFakeConfig{isolationField: "none"},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:    "conflicting isolation metadata rejected",
			envCfg:  isolatedFakeConfig{isolationField: "vm", isolationClass: "container"},
			wantErr: sandbox.ErrMissingIsolation,
		},
		{
			name:     "container rejected when VM isolation required",
			envCfg:   isolatedFakeConfig{isolationClass: "container"},
			required: sandbox.IsolationVM,
			wantErr:  sandbox.ErrMissingIsolation,
		},
		{
			name:     "linux-vm satisfies VM isolation requirement",
			envCfg:   isolatedFakeConfig{isolationClass: "linux-vm"},
			required: sandbox.IsolationVM,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeEnv := newIsolatedFakeEnv(t, tc.envCfg)
			broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
			prov, err := sandbox.New(sandbox.Options{
				Broker:            broker,
				Revisions:         src,
				RequiredIsolation: tc.required,
			})
			if err != nil {
				t.Fatalf("sandbox.New: %v", err)
			}

			req := sampleSandboxRequest("run-iso-"+sanitizeForTest(tc.name), "fakebox", repo.commit2)
			ref, err := prov.Prepare(context.Background(), req)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Prepare error = %v, want %v", err, tc.wantErr)
				}
				if ref.ID != "" {
					t.Fatalf("expected zero SandboxRef on error, got %+v", ref)
				}
				if fakeEnv.activeRoots() != 0 {
					t.Fatalf("expected partial sandbox cleanup, still have %d active roots", fakeEnv.activeRoots())
				}
				resources, listErr := broker.List(context.Background())
				if listErr != nil || len(resources) != 0 {
					t.Fatalf("expected broker cleanup on isolation failure, resources=%v err=%v", resources, listErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("Prepare unexpected error: %v", err)
			}
			if ref.Labels[sandbox.LabelIsolation] != string(sandbox.IsolationVM) {
				t.Fatalf("isolation label = %q, want %q", ref.Labels[sandbox.LabelIsolation], sandbox.IsolationVM)
			}
			if err := prov.Release(context.Background(), req.Run, ref); err != nil {
				t.Fatalf("Release: %v", err)
			}
		})
	}

	t.Run("default fakeprovider without isolation detail is rejected", func(t *testing.T) {
		fp := fakeprovider.New(fakeprovider.Config{Name: "bare-fake"})
		broker := newTestBroker(t, "bare-fake", fp, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		req := sampleSandboxRequest("run-bare-fake", "bare-fake", repo.commit2)
		ref, err := prov.Prepare(context.Background(), req)
		if !errors.Is(err, sandbox.ErrMissingIsolation) {
			t.Fatalf("Prepare error = %v, want ErrMissingIsolation", err)
		}
		if ref.ID != "" || fp.InstanceCount() != 0 {
			t.Fatalf("expected zero ref and deleted instance, ref=%+v count=%d", ref, fp.InstanceCount())
		}
	})

	t.Run("provider without workload capability fails and cleans up", func(t *testing.T) {
		caps := fakeprovider.AllCapabilities()
		caps.Workload = false
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			capabilities:   &caps,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		req := sampleSandboxRequest("run-no-workload", "fakebox", repo.commit2)
		ref, err := prov.Prepare(context.Background(), req)
		if !errors.Is(err, sandbox.ErrProvisionFailed) || !errors.Is(err, environments.ErrUnsupported) {
			t.Fatalf("Prepare error = %v, want ErrProvisionFailed + ErrUnsupported", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on unsupported workload, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})
}

func TestWaitForReadiness(t *testing.T) {
	repo := newGitRepoFixture(t)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	t.Run("polls until running then prepares workspace", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			creatingPolls:  3,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)

		waits := 0
		prov, err := sandbox.New(sandbox.Options{
			Broker:       broker,
			Revisions:    src,
			PollInterval: time.Millisecond,
			ReadyTimeout: time.Second,
			Wait: func(ctx context.Context, _ time.Duration) error {
				waits++
				return ctx.Err()
			},
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		req := sampleSandboxRequest("run-wait-ok", "fakebox", repo.commit2)
		ref, err := prov.Prepare(context.Background(), req)
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if waits != 3 {
			t.Fatalf("waits = %d, want 3", waits)
		}
		if ref.BaseCommit != repo.commit2 {
			t.Fatalf("BaseCommit = %q, want %q", ref.BaseCommit, repo.commit2)
		}
		if err := prov.Release(context.Background(), req.Run, ref); err != nil {
			t.Fatalf("Release: %v", err)
		}
	})

	t.Run("fails and cleans up when sandbox enters failed state", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			creatingPolls:  1,
			inspectState:   environments.StateFailed,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{
			Broker:       broker,
			Revisions:    src,
			PollInterval: time.Millisecond,
			Wait:         func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-wait-fail", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrNotReady) {
			t.Fatalf("Prepare error = %v, want ErrNotReady", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on failed state, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("readiness timeout cleans up partial sandbox", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			creatingPolls:  100,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{
			Broker:       broker,
			Revisions:    src,
			PollInterval: 5 * time.Millisecond,
			ReadyTimeout: 25 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-wait-timeout", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrNotReady) {
			t.Fatalf("Prepare error = %v, want ErrNotReady", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on timeout, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("cancelled context during readiness wait still cleans up sandbox", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			creatingPolls:  10,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)

		ctx, cancel := context.WithCancel(context.Background())
		prov, err := sandbox.New(sandbox.Options{
			Broker:    broker,
			Revisions: src,
			Wait: func(wctx context.Context, _ time.Duration) error {
				cancel()
				return wctx.Err()
			},
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(ctx, sampleSandboxRequest("run-wait-cancel", "fakebox", repo.commit2))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Prepare error = %v, want context.Canceled", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup after cancel, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("expired sandbox before readiness fails and cleans up", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
		})
		now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
		calls := 0
		clock := func() time.Time {
			calls++
			if calls > 2 {
				return now.Add(2 * time.Hour)
			}
			return now
		}
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, clock)
		prov, err := sandbox.New(sandbox.Options{
			Broker:    broker,
			Revisions: src,
			Now:       func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-wait-expired", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrNotReady) {
			t.Fatalf("Prepare error = %v, want ErrNotReady", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on expired sandbox, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})
}

func TestConcurrentWorkspacesAreSeparated(t *testing.T) {
	repo := newGitRepoFixture(t)
	fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
	broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}

	const count = 6
	type outcome struct {
		run    stage.Run
		ref    stage.SandboxRef
		commit string
		err    error
	}

	outcomes := make([]outcome, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			commit := repo.commit2
			if idx%2 == 1 {
				commit = repo.commit1
			}
			req := sampleSandboxRequest(fmt.Sprintf("run-conc-%d", idx), "fakebox", commit)
			ref, prepErr := prov.Prepare(context.Background(), req)
			outcomes[idx] = outcome{run: req.Run, ref: ref, commit: commit, err: prepErr}
		}(i)
	}
	wg.Wait()

	seenIDs := make(map[string]bool, count)
	seenDirs := make(map[string]bool, count)
	for i, oc := range outcomes {
		if oc.err != nil {
			t.Fatalf("run %d Prepare failed: %v", i, oc.err)
		}
		if seenIDs[oc.ref.ID] {
			t.Fatalf("duplicate sandbox ID %q across concurrent runs", oc.ref.ID)
		}
		if seenDirs[oc.ref.WorkDir] {
			t.Fatalf("duplicate WorkDir %q across concurrent runs", oc.ref.WorkDir)
		}
		seenIDs[oc.ref.ID] = true
		seenDirs[oc.ref.WorkDir] = true
		if oc.ref.BaseCommit != oc.commit {
			t.Fatalf("run %d BaseCommit = %q, want %q", i, oc.ref.BaseCommit, oc.commit)
		}

		// Write a run-specific marker file inside each sandbox.
		marker := fmt.Sprintf("marker-for-run-%d", i)
		res, runErr := broker.RunWorkload(context.Background(), oc.ref.ID, environments.WorkloadInput{
			WorkDir: oc.ref.WorkDir,
			Command: []string{"sh", "-c", `printf '%s' "$1" > run.marker`, "write-marker", marker},
		})
		if runErr != nil || res.ExitCode != 0 {
			t.Fatalf("run %d write marker failed: err=%v exit=%d", i, runErr, res.ExitCode)
		}
	}

	// Verify each workspace sees only its own marker and commit.
	for i, oc := range outcomes {
		res, runErr := broker.RunWorkload(context.Background(), oc.ref.ID, environments.WorkloadInput{
			WorkDir: oc.ref.WorkDir,
			Command: []string{"sh", "-c", `printf '%s:%s' "$(cat run.marker)" "$(git rev-parse HEAD)"`},
		})
		if runErr != nil || res.ExitCode != 0 {
			t.Fatalf("run %d read marker failed: err=%v exit=%d", i, runErr, res.ExitCode)
		}
		want := fmt.Sprintf("marker-for-run-%d:%s", i, oc.commit)
		if string(res.Stdout) != want {
			t.Fatalf("run %d workspace contents = %q, want %q", i, string(res.Stdout), want)
		}
	}

	// Release the first half and confirm the remaining half stays valid and intact.
	for i := range count / 2 {
		if err := prov.Release(context.Background(), outcomes[i].run, outcomes[i].ref); err != nil {
			t.Fatalf("Release %d: %v", i, err)
		}
	}
	for i := count / 2; i < count; i++ {
		res, runErr := broker.RunWorkload(context.Background(), outcomes[i].ref.ID, environments.WorkloadInput{
			WorkDir: outcomes[i].ref.WorkDir,
			Command: []string{"cat", "run.marker"},
		})
		want := fmt.Sprintf("marker-for-run-%d", i)
		if runErr != nil || res.ExitCode != 0 || string(res.Stdout) != want {
			t.Fatalf("surviving run %d affected by peer release: err=%v exit=%d out=%q", i, runErr, res.ExitCode, string(res.Stdout))
		}
		if err := prov.Release(context.Background(), outcomes[i].run, outcomes[i].ref); err != nil {
			t.Fatalf("Release %d: %v", i, err)
		}
	}

	if prov.ActiveCount() != 0 || fakeEnv.activeRoots() != 0 {
		t.Fatalf("expected all sandboxes released, active=%d roots=%d", prov.ActiveCount(), fakeEnv.activeRoots())
	}
}

func TestRevisionMismatchAndProvisioningFailuresCleanup(t *testing.T) {
	repo := newGitRepoFixture(t)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	t.Run("missing commit cleans up sandbox and preserves unrelated resource", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)

		unrelated, err := broker.Create(context.Background(), environments.CreateInput{
			Vendor:  "fakebox",
			Segment: environments.SegmentStable,
			Spec:    environments.Spec{Name: "unrelated-vm"},
		})
		if err != nil {
			t.Fatalf("create unrelated resource: %v", err)
		}

		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		missingSHA := strings.Repeat("a", 40)
		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-missing-sha", "fakebox", missingSHA))
		if !errors.Is(err, sandbox.ErrRevisionMismatch) {
			t.Fatalf("Prepare error = %v, want ErrRevisionMismatch", err)
		}
		if ref.ID != "" {
			t.Fatalf("expected zero SandboxRef, got %+v", ref)
		}
		if _, err := broker.Get(context.Background(), unrelated.ID); err != nil {
			t.Fatalf("unrelated resource was damaged: %v", err)
		}
		if fakeEnv.activeRoots() != 1 {
			t.Fatalf("active roots = %d, want 1 (only unrelated)", fakeEnv.activeRoots())
		}
	})

	t.Run("tampered sandbox HEAD rejected as revision mismatch and cleaned up", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			overrideHead:   repo.commit3,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-tampered-head", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrRevisionMismatch) {
			t.Fatalf("Prepare error = %v, want ErrRevisionMismatch", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on revision mismatch, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("revision source metadata mismatch rejected and cleaned up", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		mismatchedSrc := revisionSourceFunc(func(_ context.Context, _ sandbox.RevisionRequest) (sandbox.RevisionBundle, error) {
			return sandbox.RevisionBundle{
				Commit: repo.commit3,
				Ref:    "refs/forge-flows/target",
				Bundle: []byte("dummy"),
			}, nil
		})
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: mismatchedSrc})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-src-mismatch", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrRevisionMismatch) {
			t.Fatalf("Prepare error = %v, want ErrRevisionMismatch", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on source commit mismatch, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("bundle size limit enforced and cleans up sandbox", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{
			Broker:         broker,
			Revisions:      src,
			MaxBundleBytes: 16, // far smaller than any Git bundle
		})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-too-big", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrBundleTooLarge) {
			t.Fatalf("Prepare error = %v, want ErrBundleTooLarge", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on oversized bundle, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("checkout workload failure cleans up sandbox", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			workloadFail:   true,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-workload-fail", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrProvisionFailed) {
			t.Fatalf("Prepare error = %v, want ErrProvisionFailed", err)
		}
		if ref.ID != "" || fakeEnv.activeRoots() != 0 {
			t.Fatalf("expected cleanup on workload failure, ref=%+v roots=%d", ref, fakeEnv.activeRoots())
		}
	})

	t.Run("broker create failure returns ErrProvisionFailed without touching unrelated work", func(t *testing.T) {
		createErr := errors.New("quota exceeded")
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			isolationClass: "container",
			createErr:      createErr,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-create-fail", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrProvisionFailed) || !errors.Is(err, createErr) {
			t.Fatalf("Prepare error = %v, want ErrProvisionFailed wrapping quota exceeded", err)
		}
		if ref.ID != "" {
			t.Fatalf("expected zero SandboxRef, got %+v", ref)
		}
	})

	t.Run("partial-failure cleanup error is joined without returning a handle", func(t *testing.T) {
		delErr := errors.New("vendor delete timeout")
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{
			omitIsolation: true,
			deleteErr:     delErr,
		})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		ref, err := prov.Prepare(context.Background(), sampleSandboxRequest("run-cleanup-fail", "fakebox", repo.commit2))
		if !errors.Is(err, sandbox.ErrMissingIsolation) || !errors.Is(err, delErr) {
			t.Fatalf("Prepare error = %v, want both ErrMissingIsolation and delete error", err)
		}
		if ref.ID != "" {
			t.Fatalf("expected zero SandboxRef, got %+v", ref)
		}
	})
}

func TestReleaseOwnershipAndPreserveUnrelatedWork(t *testing.T) {
	repo := newGitRepoFixture(t)
	fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
	broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}

	// Unrelated resource managed directly in the shared broker.
	unrelated, err := broker.Create(context.Background(), environments.CreateInput{
		Vendor:  "fakebox",
		Segment: environments.SegmentStable,
		Spec:    environments.Spec{Name: "operator-stable-vm"},
	})
	if err != nil {
		t.Fatalf("create unrelated: %v", err)
	}

	reqA := sampleSandboxRequest("run-owner-a", "fakebox", repo.commit2)
	refA, err := prov.Prepare(context.Background(), reqA)
	if err != nil {
		t.Fatalf("Prepare A: %v", err)
	}

	reqB := sampleSandboxRequest("run-owner-b", "fakebox", repo.commit2)
	refB, err := prov.Prepare(context.Background(), reqB)
	if err != nil {
		t.Fatalf("Prepare B: %v", err)
	}

	// Wrong run cannot release Run B's sandbox.
	if err := prov.Release(context.Background(), reqA.Run, refB); !errors.Is(err, sandbox.ErrOwnershipMismatch) {
		t.Fatalf("Release B as A = %v, want ErrOwnershipMismatch", err)
	}
	// Run A cannot release an unrelated broker resource.
	if err := prov.Release(context.Background(), reqA.Run, stage.SandboxRef{ID: unrelated.ID}); !errors.Is(err, sandbox.ErrOwnershipMismatch) {
		t.Fatalf("Release unrelated = %v, want ErrOwnershipMismatch", err)
	}

	// Simulate restart: fresh Provisioner without in-memory leases verifies ownership via Broker.Get labels.
	restarted, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
	if err != nil {
		t.Fatalf("restarted sandbox.New: %v", err)
	}
	if err := restarted.Release(context.Background(), reqA.Run, refB); !errors.Is(err, sandbox.ErrOwnershipMismatch) {
		t.Fatalf("restarted Release B as A = %v, want ErrOwnershipMismatch", err)
	}
	if err := restarted.Release(context.Background(), reqA.Run, stage.SandboxRef{ID: unrelated.ID}); !errors.Is(err, sandbox.ErrOwnershipMismatch) {
		t.Fatalf("restarted Release unrelated = %v, want ErrOwnershipMismatch", err)
	}
	if err := restarted.Release(context.Background(), reqA.Run, refA); err != nil {
		t.Fatalf("restarted Release A: %v", err)
	}

	// Unrelated resource and Run B remain untouched.
	if _, err := broker.Get(context.Background(), unrelated.ID); err != nil {
		t.Fatalf("unrelated resource removed: %v", err)
	}
	if _, err := broker.Get(context.Background(), refB.ID); err != nil {
		t.Fatalf("Run B sandbox removed: %v", err)
	}
	if err := prov.Release(context.Background(), reqB.Run, refB); err != nil {
		t.Fatalf("Release B: %v", err)
	}
}

func TestConnectedCheckoutsSourceViaConnector(t *testing.T) {
	repo := newGitRepoFixture(t)
	secretToken := "connector-client-secret-xyz-42"

	for _, tc := range []struct {
		name        string
		allowAnySHA bool
	}{
		{name: "direct commit fetch", allowAnySHA: true},
		{name: "branch ref fallback verifies exact older commit", allowAnySHA: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, src := newConnectedCheckoutFixture(t, repo, "gh-prod", "acme/app", secretToken, tc.allowAnySHA)

			// Pre-existing unrelated checkout must be preserved across staging cleanup.
			unrelatedCheckout, err := mgr.Create(context.Background(), checkouts.Input{
				Repository: checkouts.Repository{Source: "gh-prod", Path: "acme/app"},
				Reference:  "main",
				Mode:       checkouts.Isolated,
			})
			if err != nil {
				t.Fatalf("create unrelated checkout: %v", err)
			}

			fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
			broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
			prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
			if err != nil {
				t.Fatalf("sandbox.New: %v", err)
			}

			req := sampleSandboxRequest("run-conn-"+sanitizeForTest(tc.name), "fakebox", repo.commit2)
			ref, err := prov.Prepare(context.Background(), req)
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			if ref.BaseCommit != repo.commit2 {
				t.Fatalf("BaseCommit = %q, want %q", ref.BaseCommit, repo.commit2)
			}

			// Verify sandbox checked out commit2 and contains zero connector credentials.
			res, err := broker.RunWorkload(context.Background(), ref.ID, environments.WorkloadInput{
				WorkDir: ref.WorkDir,
				Command: []string{
					"sh", "-c",
					`set -eu
					printf 'HEAD=%s\n' "$(git rev-parse HEAD)"
					cat .git/config`,
				},
			})
			if err != nil || res.ExitCode != 0 {
				t.Fatalf("verify sandbox failed: err=%v exit=%d stderr=%s", err, res.ExitCode, res.Stderr)
			}
			if !strings.Contains(string(res.Stdout), "HEAD="+repo.commit2) {
				t.Fatalf("sandbox HEAD mismatch:\n%s", res.Stdout)
			}
			if strings.Contains(string(res.Stdout), secretToken) {
				t.Fatal("connector secret leaked into sandbox .git/config")
			}

			rawRef, _ := json.Marshal(ref)
			if strings.Contains(string(rawRef), secretToken) {
				t.Fatal("connector secret leaked into SandboxRef")
			}

			// Staging checkout was removed immediately; unrelated checkout remains intact.
			listed, err := mgr.List(context.Background())
			if err != nil {
				t.Fatalf("checkouts.List: %v", err)
			}
			if len(listed) != 1 || listed[0].ID != unrelatedCheckout.ID {
				t.Fatalf("expected only unrelated checkout %q to remain, got %+v", unrelatedCheckout.ID, listed)
			}

			if err := prov.Release(context.Background(), req.Run, ref); err != nil {
				t.Fatalf("Release: %v", err)
			}
		})
	}
}

func TestRunnerIntegrationLifecycle(t *testing.T) {
	repo := newGitRepoFixture(t)
	src, err := sandbox.NewLocalSource(map[string]string{"acme/app": repo.dir})
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}

	bp := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "deploy-autofix-test",
		Nodes: []blueprint.Node{
			{
				ID:   "trig",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event: "forge.pipeline.completed",
					Filter: blueprint.EventFilter{
						DefaultBranchOnly: true,
						Results:           []string{"failure"},
					},
				},
			},
			{
				ID:   "box",
				Kind: blueprint.KindSandbox,
				Sandbox: &blueprint.SandboxConfig{
					Vendor:     "fakebox",
					Segment:    "on_demand",
					Image:      "forge-sandbox:v1",
					Checkout:   true,
					TTLMinutes: 30,
				},
			},
			{
				ID:   "fix",
				Kind: blueprint.KindPrompt,
				Prompt: &blueprint.PromptConfig{
					Prompt:     "Fix the deployment failure.",
					PolicyMode: "edit",
				},
			},
			{
				ID:       "pr",
				Kind:     blueprint.KindCreatePR,
				CreatePR: &blueprint.CreatePRConfig{Draft: true},
			},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "trig", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "box", Port: blueprint.PortTrigger}},
			{From: blueprint.Endpoint{Node: "box", Port: blueprint.PortSandbox}, To: blueprint.Endpoint{Node: "fix", Port: blueprint.PortSandbox}},
			{From: blueprint.Endpoint{Node: "fix", Port: blueprint.PortFix}, To: blueprint.Endpoint{Node: "pr", Port: blueprint.PortFix}},
		},
	}

	t.Run("sandbox stays valid until fix is consumed by create_pr then released", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		var capturedSandbox stage.SandboxRef
		r := runner.New(runner.Handlers{
			Trigger: triggerFunc(func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
				return req.Event, nil
			}),
			Sandbox: prov,
			Prompt: promptFunc(func(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
				capturedSandbox = req.Sandbox
				res, runErr := broker.RunWorkload(ctx, req.Sandbox.ID, environments.WorkloadInput{
					WorkDir: req.Sandbox.WorkDir,
					Command: []string{
						"sh", "-c",
						`set -eu
						git config user.name "Agent"
						git config user.email "agent@example.invalid"
						git checkout -q -b flow/fix
						printf 'replicas: 3\n' > deploy.yaml
						git add deploy.yaml
						git commit -q -m "fix replicas"
						git rev-parse HEAD`,
					},
				})
				if runErr != nil || res.ExitCode != 0 {
					return stage.FixResult{}, fmt.Errorf("prompt workload failed: %v %s", runErr, res.Stderr)
				}
				return stage.FixResult{
					SandboxID:  req.Sandbox.ID,
					Summary:    "Fixed replica count",
					Branch:     "flow/fix",
					BaseCommit: req.Sandbox.BaseCommit,
					HeadCommit: strings.TrimSpace(string(res.Stdout)),
				}, nil
			}),
			CreatePR: createPRFunc(func(ctx context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
				// Sandbox handle MUST still be valid while create_pr consumes the fix!
				res, runErr := broker.RunWorkload(ctx, req.Fix.SandboxID, environments.WorkloadInput{
					WorkDir: capturedSandbox.WorkDir,
					Command: []string{"git", "rev-parse", "--verify", req.Fix.HeadCommit},
				})
				if runErr != nil || res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) != req.Fix.HeadCommit {
					return stage.ProposalRef{}, fmt.Errorf("sandbox unavailable during PR creation: err=%v exit=%d", runErr, res.ExitCode)
				}
				return stage.ProposalRef{
					Connection: req.Trigger.Connection,
					Repository: req.Trigger.Repository,
					Number:     42,
					HeadCommit: req.Fix.HeadCommit,
				}, nil
			}),
		}, runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		ev := sampleSandboxRequest("unused", "fakebox", repo.commit2).Trigger
		ev.Pipeline = &stage.PipelineContext{ID: "9001", Phase: "finished", Result: "failure"}
		deliveries, err := r.Deliver(context.Background(), ev)
		if err != nil || len(deliveries) != 1 {
			t.Fatalf("Deliver: err=%v len=%d", err, len(deliveries))
		}
		snap := deliveries[0].Snapshot
		if snap.Status != runner.RunSucceeded {
			t.Fatalf("run status = %s, err = %s, cleanup = %v", snap.Status, snap.Error, snap.CleanupErrors)
		}
		if len(snap.CleanupErrors) != 0 {
			t.Fatalf("unexpected cleanup errors: %v", snap.CleanupErrors)
		}
		if prov.ActiveCount() != 0 || fakeEnv.activeRoots() != 0 {
			t.Fatalf("sandbox not released after run completion: active=%d roots=%d", prov.ActiveCount(), fakeEnv.activeRoots())
		}
	})

	t.Run("prompt failure causes runner to release sandbox", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		r := runner.New(runner.Handlers{
			Trigger: triggerFunc(func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
				return req.Event, nil
			}),
			Sandbox: prov,
			Prompt: promptFunc(func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
				return stage.FixResult{}, errors.New("agent failed")
			}),
			CreatePR: createPRFunc(func(_ context.Context, _ stage.CreatePRRequest) (stage.ProposalRef, error) {
				t.Fatal("create_pr must not run after prompt failure")
				return stage.ProposalRef{}, nil
			}),
		}, runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		ev := sampleSandboxRequest("unused-fail", "fakebox", repo.commit2).Trigger
		ev.Pipeline = &stage.PipelineContext{ID: "9002", Phase: "finished", Result: "failure"}
		deliveries, err := r.Deliver(context.Background(), ev)
		if err != nil || len(deliveries) != 1 {
			t.Fatalf("Deliver: err=%v len=%d", err, len(deliveries))
		}
		if deliveries[0].Snapshot.Status != runner.RunFailed {
			t.Fatalf("status = %s, want failed", deliveries[0].Snapshot.Status)
		}
		if prov.ActiveCount() != 0 || fakeEnv.activeRoots() != 0 {
			t.Fatalf("sandbox leaked after prompt failure: active=%d roots=%d", prov.ActiveCount(), fakeEnv.activeRoots())
		}
	})

	t.Run("waiting prompt keeps sandbox alive until cancelled", func(t *testing.T) {
		fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
		broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)
		prov, err := sandbox.New(sandbox.Options{Broker: broker, Revisions: src})
		if err != nil {
			t.Fatalf("sandbox.New: %v", err)
		}

		var waitingRef stage.SandboxRef
		r := runner.New(runner.Handlers{
			Trigger: triggerFunc(func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
				return req.Event, nil
			}),
			Sandbox: prov,
			Prompt: promptFunc(func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
				waitingRef = req.Sandbox
				return stage.FixResult{}, runner.Pending("waiting for subagents")
			}),
			CreatePR: createPRFunc(func(_ context.Context, _ stage.CreatePRRequest) (stage.ProposalRef, error) {
				t.Fatal("create_pr must not run on cancel")
				return stage.ProposalRef{}, nil
			}),
		}, runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatalf("Register: %v", err)
		}

		ev := sampleSandboxRequest("unused-wait", "fakebox", repo.commit2).Trigger
		ev.Pipeline = &stage.PipelineContext{ID: "9003", Phase: "finished", Result: "failure"}
		deliveries, err := r.Deliver(context.Background(), ev)
		if err != nil || len(deliveries) != 1 {
			t.Fatalf("Deliver: err=%v len=%d", err, len(deliveries))
		}
		if deliveries[0].Snapshot.Status != runner.RunWaiting {
			t.Fatalf("status = %s, want waiting", deliveries[0].Snapshot.Status)
		}
		if prov.ActiveCount() != 1 || waitingRef.ID == "" {
			t.Fatalf("expected sandbox to stay active while waiting: active=%d ref=%+v", prov.ActiveCount(), waitingRef)
		}

		if _, err := r.Cancel(context.Background(), deliveries[0].RunID, "operator aborted"); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if prov.ActiveCount() != 0 || fakeEnv.activeRoots() != 0 {
			t.Fatalf("sandbox leaked after cancel: active=%d roots=%d", prov.ActiveCount(), fakeEnv.activeRoots())
		}
	})
}

func TestNoCheckoutModeAndValidation(t *testing.T) {
	fakeEnv := newIsolatedFakeEnv(t, isolatedFakeConfig{isolationClass: "container"})
	broker := newTestBroker(t, "fakebox", fakeEnv.provider, nil)

	prov, err := sandbox.New(sandbox.Options{
		Broker:        broker,
		DefaultVendor: "fakebox",
		DefaultTTL:    -1, // disable automatic expiration for test
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}

	req := sampleSandboxRequest("run-no-checkout", "", "")
	req.Config.Vendor = ""
	req.Config.Checkout = false
	req.Config.TTLMinutes = 0
	ref, err := prov.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("Prepare(Checkout: false): %v", err)
	}
	if ref.Vendor != "fakebox" || ref.WorkDir == "" || ref.ExpiresAt != nil {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	if err := prov.Release(context.Background(), req.Run, ref); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// Option validation failures.
	if _, err := sandbox.New(sandbox.Options{}); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("nil broker error = %v, want ErrInvalid", err)
	}
	if _, err := sandbox.New(sandbox.Options{Broker: broker, RequiredIsolation: "invalid"}); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("invalid isolation error = %v, want ErrInvalid", err)
	}
	if _, err := sandbox.New(sandbox.Options{Broker: broker, MaxBundleBytes: environments.MaxWorkloadFileBytes + 1}); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("oversized max bundle error = %v, want ErrInvalid", err)
	}
	if _, err := sandbox.New(sandbox.Options{Broker: broker, WorkDirRoot: "../escape"}); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("unsafe workdir root error = %v, want ErrInvalid", err)
	}

	// Request validation failures (zero side effects).
	badReq := sampleSandboxRequest("run-bad-sha", "fakebox", "not-a-sha")
	if _, err := prov.Prepare(context.Background(), badReq); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("short sha error = %v, want ErrInvalid", err)
	}

	credRepoReq := sampleSandboxRequest("run-cred-repo", "fakebox", strings.Repeat("b", 40))
	credRepoReq.Trigger.Repository = "https://user:secret@github.com/acme/app"
	if _, err := prov.Prepare(context.Background(), credRepoReq); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("url repo error = %v, want ErrInvalid", err)
	}

	reservedLabelReq := sampleSandboxRequest("run-reserved-label", "fakebox", strings.Repeat("b", 40))
	reservedLabelReq.Config.Labels["forge-flows/run-id"] = "spoofed"
	if _, err := prov.Prepare(context.Background(), reservedLabelReq); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("reserved label error = %v, want ErrInvalid", err)
	}

	stableTTLReq := sampleSandboxRequest("run-stable-ttl", "fakebox", strings.Repeat("b", 40))
	stableTTLReq.Config.Segment = "stable"
	stableTTLReq.Config.TTLMinutes = 10
	if _, err := prov.Prepare(context.Background(), stableTTLReq); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("stable+TTL error = %v, want ErrInvalid", err)
	}

	if fakeEnv.activeRoots() != 0 {
		t.Fatalf("validation failures must not provision sandboxes, roots=%d", fakeEnv.activeRoots())
	}

	// Source constructors reject invalid config.
	if _, err := sandbox.NewCheckoutsSource(nil); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("NewCheckoutsSource(nil) = %v, want ErrInvalid", err)
	}
	if _, err := sandbox.NewLocalSource(nil); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("NewLocalSource(nil) = %v, want ErrInvalid", err)
	}
	if _, err := sandbox.ResolveFromConnector(nil)(context.Background(), "gh"); !errors.Is(err, sandbox.ErrInvalid) {
		t.Fatalf("ResolveFromConnector(nil) = %v, want ErrInvalid", err)
	}
}

type triggerFunc func(context.Context, stage.TriggerRequest) (stage.TriggerContext, error)

func (f triggerFunc) Resolve(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	return f(ctx, req)
}

type promptFunc func(context.Context, stage.PromptRequest) (stage.FixResult, error)

func (f promptFunc) Execute(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
	return f(ctx, req)
}

type createPRFunc func(context.Context, stage.CreatePRRequest) (stage.ProposalRef, error)

func (f createPRFunc) Create(ctx context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
	return f(ctx, req)
}

type revisionSourceFunc func(context.Context, sandbox.RevisionRequest) (sandbox.RevisionBundle, error)

func (f revisionSourceFunc) FetchBundle(ctx context.Context, req sandbox.RevisionRequest) (sandbox.RevisionBundle, error) {
	return f(ctx, req)
}

func sanitizeForTest(s string) string {
	return strings.NewReplacer(" ", "-", "/", "-").Replace(s)
}
