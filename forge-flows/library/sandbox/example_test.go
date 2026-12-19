package sandbox_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/sandbox"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func ExampleProvisioner() {
	ctx := context.Background()

	// Create a disposable local repository with a commit to check out.
	tmpRoot, err := os.MkdirTemp("", "sandbox-example-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	repoDir := filepath.Join(tmpRoot, "repo")
	sbxRoot := filepath.Join(tmpRoot, "sandbox")
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		panic(err)
	}
	if err := os.MkdirAll(sbxRoot, 0o700); err != nil {
		panic(err)
	}

	mustGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + repoDir,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			panic(fmt.Sprintf("git %v: %v: %s", args, err, out))
		}
		return strings.TrimSpace(string(out))
	}

	mustGit("init", "-q", "-b", "main")
	mustGit("config", "user.name", "Example")
	mustGit("config", "user.email", "example@example.invalid")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		panic(err)
	}
	mustGit("add", "README.md")
	mustGit("commit", "-q", "-m", "initial")
	commit := mustGit("rev-parse", "HEAD")

	// Register an isolated provider with the forge-environments broker.
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "example-vendor",
		OnInspect: func(_ context.Context, _ string) (environments.ProviderInspection, error) {
			return environments.ProviderInspection{
				State:      environments.StateRunning,
				ObservedAt: time.Now().UTC(),
				Details:    map[string]string{"class": "container"},
			}, nil
		},
		OnRunWorkload: func(ctx context.Context, _ string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
			for rel, data := range in.Files {
				dest := filepath.Join(sbxRoot, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
					return environments.WorkloadResult{}, err
				}
				if err := os.WriteFile(dest, data, 0o600); err != nil {
					return environments.WorkloadResult{}, err
				}
			}
			cmd := exec.CommandContext(ctx, in.Command[0], in.Command[1:]...)
			cmd.Dir = sbxRoot
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + sbxRoot}
			out, err := cmd.Output()
			if err != nil {
				return environments.WorkloadResult{ExitCode: 1}, nil
			}
			return environments.WorkloadResult{ExitCode: 0, Stdout: out}, nil
		},
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{"example-vendor": provider},
	})
	if err != nil {
		panic(err)
	}
	defer func() { _ = broker.Close() }()

	revs, err := sandbox.NewLocalSource(map[string]string{"acme/app": repoDir})
	if err != nil {
		panic(err)
	}

	prov, err := sandbox.New(sandbox.Options{
		Broker:    broker,
		Revisions: revs,
	})
	if err != nil {
		panic(err)
	}

	run := stage.Run{ID: "run-1", BlueprintID: "deploy-autofix"}
	ref, err := prov.Prepare(ctx, stage.SandboxRequest{
		Run:    run,
		NodeID: "fix-sandbox",
		Config: blueprint.SandboxConfig{
			Vendor:   "example-vendor",
			Segment:  "on_demand",
			Image:    "forge-sandbox:v1",
			Checkout: true,
		},
		Trigger: stage.TriggerContext{
			EventID:    "evt-1",
			EventType:  "forge.pipeline.completed",
			Repository: "acme/app",
			Branch:     "main",
			Commit:     commit,
		},
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("vendor=%s repo=%s matched=%t isolation=%s\n",
		ref.Vendor, ref.Repository, ref.BaseCommit == commit, ref.Labels[sandbox.LabelIsolation])

	if err := prov.Release(ctx, run, ref); err != nil {
		panic(err)
	}
	fmt.Printf("active=%d\n", prov.ActiveCount())

	// Output:
	// vendor=example-vendor repo=acme/app matched=true isolation=container
	// active=0
}
