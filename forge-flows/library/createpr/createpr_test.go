package createpr_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func prepareSandboxFix(t *testing.T, f *fakeForge, baseSHA, fixBranch string) (workDir, headSHA string) {
	t.Helper()
	workDir = f.cloneSandbox(baseSHA)
	f.runGit(workDir, "checkout", "-q", "-B", fixBranch)

	// Modify existing file, add executable script, add symlink, delete README.
	if err := os.WriteFile(filepath.Join(workDir, "cmd", "app", "main.go"), []byte("package main\n\nfunc main() { println(\"fixed\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "scripts", "check.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("cmd/app/main.go", filepath.Join(workDir, "main-link.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workDir, "README.md")); err != nil {
		t.Fatal(err)
	}

	f.runGit(workDir, "add", "-A")
	f.runGit(workDir,
		"-c", "user.name=agent-bot",
		"-c", "user.email=agent@example.com",
		"commit", "-q", "-m", "fix: repair deployment entrypoint",
	)
	headSHA = strings.TrimSpace(f.runGit(workDir, "rev-parse", "--verify", "HEAD"))
	return workDir, headSHA
}

func makeFixResult(sandboxID, workDir, fixBranch, baseSHA, headSHA string, files []string) stage.FixResult {
	return stage.FixResult{
		AgentID:       "agent-root-1",
		SessionID:     "sess-1",
		SandboxID:     sandboxID,
		Summary:       "Fixed deployment failure by updating main entrypoint.\nAdded check script and cleaned unused README.",
		Branch:        fixBranch,
		BaseCommit:    baseSHA,
		HeadCommit:    headSHA,
		ChangedFiles:  files,
		SubagentCount: 1,
		Evidence: []stage.Evidence{{
			Kind:       stage.EvidenceWorkspace,
			Title:      "Completed workspace fix",
			SourceNode: "investigate-and-fix",
			SourcePort: blueprint.PortFix,
			Commit:     headSHA,
			Path:       workDir,
			Summary:    "sandbox=" + sandboxID + " branch=" + fixBranch + " head=" + headSHA + " base=" + baseSHA + "\n 4 files changed",
		}},
	}
}

func TestCreateAcrossForgesWithWorkloadExtractor(t *testing.T) {
	cases := []struct {
		name          string
		kind          forgeauth.Kind
		repo          string
		defaultBranch string
	}{
		{name: "github", kind: forgeauth.GitHub, repo: "acme/app", defaultBranch: "main"},
		{name: "gitlab", kind: forgeauth.GitLab, repo: "group/sub/app", defaultBranch: "trunk"},
		{name: "forgejo", kind: forgeauth.Forgejo, repo: "acme/app", defaultBranch: "main"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeForge(t, tc.kind, tc.repo, tc.defaultBranch)
			baseSHA := f.baseCommit()
			workDir, headSHA := prepareSandboxFix(t, f, baseSHA, "forge-flows/fix/run-42-prompt")

			broker := &fakeWorkloadBroker{}
			extractor, err := createpr.NewWorkloadExtractor(broker, createpr.WorkloadExtractorOptions{})
			if err != nil {
				t.Fatalf("NewWorkloadExtractor: %v", err)
			}

			treeVerifier, err := createpr.NewAgentTreeVerifier(&fakeAgentTree{
				root: agent.Agent{
					ID:           "agent-root-1",
					State:        agent.StateIdle,
					Turns:        2,
					ResultStatus: transcript.StatusSuccess,
				},
				members: []agent.Agent{{
					ID:           "agent-child-1",
					Root:         "agent-root-1",
					State:        agent.StateIdle,
					Turns:        1,
					ResultStatus: transcript.StatusSuccess,
				}},
			})
			if err != nil {
				t.Fatalf("NewAgentTreeVerifier: %v", err)
			}

			st, err := createpr.New(createpr.Options{
				Sources:      createpr.StaticSources(f.source("conn-1", true)),
				Extractor:    extractor,
				TreeVerifier: treeVerifier,
			})
			if err != nil {
				t.Fatalf("createpr.New: %v", err)
			}

			run, trig := baseRunAndTrigger("conn-1", tc.repo, tc.defaultBranch, baseSHA)
			fix := makeFixResult("sbx-1", workDir, "forge-flows/fix/run-42-prompt", baseSHA, headSHA,
				[]string{"README.md", "cmd/app/main.go", "main-link.go", "scripts/check.sh"})

			req := stage.CreatePRRequest{
				Run:    run,
				NodeID: "open-fix-pr",
				Config: blueprint.CreatePRConfig{
					Title:           "fix: resolve default-branch deployment failure",
					Description:     "Automated fix generated after a failed deployment pipeline.",
					BranchPrefix:    "flow/deploy-fix/",
					Draft:           true,
					IncludeEvidence: true,
				},
				Fix:      fix,
				Trigger:  trig,
				Evidence: stage.InheritEvidence(trig, fix.Evidence),
			}

			proposal, err := st.Create(context.Background(), req)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}

			wantBranch := "flow/deploy-fix/run-42-open-fix-pr"
			if proposal.Connection != "conn-1" || proposal.Repository != tc.repo || proposal.Number != 1 {
				t.Fatalf("unexpected proposal identity: %+v", proposal)
			}
			if proposal.SourceBranch != wantBranch || proposal.TargetBranch != tc.defaultBranch {
				t.Fatalf("branches = (%q -> %q), want (%q -> %q)",
					proposal.SourceBranch, proposal.TargetBranch, wantBranch, tc.defaultBranch)
			}
			if !proposal.Draft || proposal.State != "open" || proposal.WebURL == "" {
				t.Fatalf("unexpected proposal state/url: %+v", proposal)
			}

			// Verify target branch was NEVER overwritten and distinct source branch exists on forge.
			if gotBase := f.revParse("refs/heads/" + tc.defaultBranch); gotBase != baseSHA {
				t.Fatalf("target branch moved to %s, want %s", gotBase, baseSHA)
			}
			publishedSHA := f.revParse("refs/heads/" + wantBranch)
			if publishedSHA == "" || publishedSHA == baseSHA || proposal.HeadCommit != publishedSHA {
				t.Fatalf("published head mismatch: ref=%q proposal=%q base=%q", publishedSHA, proposal.HeadCommit, baseSHA)
			}

			// Verify pushed commit parent, trailers, and file contents/modes on the forge.
			cm, ok := f.readCommitMeta(publishedSHA)
			if !ok || len(cm.parents) != 1 || cm.parents[0] != baseSHA {
				t.Fatalf("published commit parents = %v, want [%s]", cm.parents, baseSHA)
			}
			if !strings.Contains(cm.commitMsgRaw, "Forge-Flows-Run: run-42") ||
				!strings.Contains(cm.commitMsgRaw, "Forge-Flows-Fix-Commit: "+headSHA) {
				t.Fatalf("missing trailers in commit message:\n%s", cm.commitMsgRaw)
			}
			if got := f.runGit(f.bareDir, "show", publishedSHA+":cmd/app/main.go"); !strings.Contains(got, `println("fixed")`) {
				t.Fatalf("unexpected main.go content: %q", got)
			}
			if got := f.runGit(f.bareDir, "show", publishedSHA+":main-link.go"); got != "cmd/app/main.go" {
				t.Fatalf("unexpected symlink target: %q", got)
			}
			if _, err := f.runGitAllowFail(f.bareDir, "cat-file", "-e", publishedSHA+":README.md"); err == nil {
				t.Fatal("expected README.md to be deleted in published commit")
			}

			// Verify PR description includes sanitized evidence (no ANSI / bidi) and no merge was called.
			if len(f.prs) != 1 {
				t.Fatalf("expected 1 PR, got %d", len(f.prs))
			}
			desc := f.prs[0].Description
			if !strings.Contains(desc, "Automated fix generated") || !strings.Contains(desc, "## Evidence") {
				t.Fatalf("unexpected PR description:\n%s", desc)
			}
			if strings.Contains(desc, "\x1b[") || strings.Contains(desc, "\u202e") {
				t.Fatalf("PR description still contains unsanitized ANSI/bidi sequences:\n%q", desc)
			}
			if f.mergeCalls != 0 {
				t.Fatalf("merge must never be requested, got %d calls", f.mergeCalls)
			}
		})
	}
}

func TestCreateParametersAndDefaults(t *testing.T) {
	f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
	baseSHA := f.baseCommit()
	f.createBranch("release/v1", baseSHA)

	ext := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository: req.Repository,
			BaseCommit: req.BaseCommit,
			HeadCommit: req.HeadCommit,
			Changes: []code.FileChange{{
				Path:    "cmd/app/main.go",
				Mode:    code.ModeFile,
				Content: []byte("package main\n\nfunc main() { println(\"v2\") }\n"),
			}},
		}, nil
	})

	st, err := createpr.New(createpr.Options{
		Sources:   createpr.StaticSources(f.source("conn-1", true)),
		Extractor: ext,
	})
	if err != nil {
		t.Fatal(err)
	}

	run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
	fakeHead := strings.Repeat("b", 40)
	req := stage.CreatePRRequest{
		Run:    run,
		NodeID: "pr",
		Config: blueprint.CreatePRConfig{
			TargetBranch:    "release/v1",
			Draft:           false,
			IncludeEvidence: false,
		},
		Fix: stage.FixResult{
			SandboxID:    "sbx-1",
			Summary:      "Fix nil pointer in handler\n\nDetailed explanation.",
			Branch:       "fix/custom-branch",
			BaseCommit:   baseSHA,
			HeadCommit:   fakeHead,
			ChangedFiles: []string{"cmd/app/main.go"},
		},
		Trigger:  trig,
		Evidence: trig.Evidence,
	}

	proposal, err := st.Create(context.Background(), req)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if proposal.Title != "Fix nil pointer in handler" {
		t.Fatalf("Title = %q, want default from fix summary first line", proposal.Title)
	}
	if proposal.SourceBranch != "fix/custom-branch" || proposal.TargetBranch != "release/v1" {
		t.Fatalf("branches = (%q -> %q)", proposal.SourceBranch, proposal.TargetBranch)
	}
	if proposal.Draft {
		t.Fatal("expected Draft=false")
	}
	if strings.Contains(f.prs[0].Description, "## Evidence") {
		t.Fatalf("expected evidence section omitted when IncludeEvidence=false:\n%s", f.prs[0].Description)
	}
}

func TestCreatePublishedOnForgeUsesUpdateRefs(t *testing.T) {
	f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
	baseSHA := f.baseCommit()
	pushedSHA := f.commitOnBare(baseSHA, "fix: pre-transferred commit", map[string]string{
		"cmd/app/main.go": "package main\n\nfunc main() { println(\"remote\") }\n",
	})

	ext := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository:       req.Repository,
			BaseCommit:       req.BaseCommit,
			HeadCommit:       req.HeadCommit,
			PublishedOnForge: true,
		}, nil
	})

	st, err := createpr.New(createpr.Options{
		Sources:   createpr.StaticSources(f.source("conn-1", true)),
		Extractor: ext,
	})
	if err != nil {
		t.Fatal(err)
	}

	run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
	req := stage.CreatePRRequest{
		Run:    run,
		NodeID: "pr",
		Config: blueprint.CreatePRConfig{BranchPrefix: "flow/ref/"},
		Fix: stage.FixResult{
			SandboxID:    "sbx-1",
			Summary:      "Pre-transferred fix",
			Branch:       "local-fix",
			BaseCommit:   baseSHA,
			HeadCommit:   pushedSHA,
			ChangedFiles: []string{"cmd/app/main.go"},
		},
		Trigger: trig,
	}

	proposal, err := st.Create(context.Background(), req)
	if err != nil {
		t.Fatalf("Create(PublishedOnForge): %v", err)
	}
	if proposal.HeadCommit != pushedSHA {
		t.Fatalf("HeadCommit = %q, want %q", proposal.HeadCommit, pushedSHA)
	}
	if got := f.revParse("refs/heads/" + proposal.SourceBranch); got != pushedSHA {
		t.Fatalf("ref %s = %q, want %q", proposal.SourceBranch, got, pushedSHA)
	}

	// Empty forge commit (same tree as base) must be rejected without creating a branch or PR.
	emptySHA := f.commitOnBare(baseSHA, "empty commit", nil)
	reqEmpty := req
	reqEmpty.Run.ID = "run-empty"
	reqEmpty.Fix.HeadCommit = emptySHA
	reqEmpty.Fix.ChangedFiles = nil
	if _, err := st.Create(context.Background(), reqEmpty); !errors.Is(err, createpr.ErrEmptyFix) {
		t.Fatalf("expected ErrEmptyFix for empty forge commit, got %v", err)
	}
	if f.hasRef("refs/heads/flow/ref/run-empty-pr") {
		t.Fatal("empty forge commit must not create a branch")
	}
}

func TestRejectedInvalidAbsentEmptyUnfinishedAndMismatchedFixes(t *testing.T) {
	f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
	baseSHA := f.baseCommit()
	otherBranchSHA := f.commitOnBare(baseSHA, "other", map[string]string{"README.md": "other\n"})
	f.createBranch("develop", otherBranchSHA)

	validChange := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository: req.Repository,
			BaseCommit: req.BaseCommit,
			HeadCommit: req.HeadCommit,
			Changes:    []code.FileChange{{Path: "README.md", Mode: code.ModeFile, Content: []byte("fixed\n")}},
		}, nil
	})

	newStage := func(ext createpr.ChangeExtractor, tv createpr.TreeVerifier) *createpr.Stage {
		t.Helper()
		st, err := createpr.New(createpr.Options{
			Sources:      createpr.StaticSources(f.source("conn-1", true)),
			Extractor:    ext,
			TreeVerifier: tv,
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	baseReq := func() stage.CreatePRRequest {
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		return stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				AgentID:      "agent-1",
				SandboxID:    "sbx-1",
				Summary:      "Apply fix",
				Branch:       "local/fix",
				BaseCommit:   baseSHA,
				HeadCommit:   strings.Repeat("c", 40),
				ChangedFiles: []string{"README.md"},
			},
			Trigger: trig,
		}
	}

	t.Run("absent fix", func(t *testing.T) {
		req := baseReq()
		req.Fix = stage.FixResult{}
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrFixNotReady) {
			t.Fatalf("got %v, want ErrFixNotReady", err)
		}
	})

	t.Run("empty fix head equals base", func(t *testing.T) {
		req := baseReq()
		req.Fix.HeadCommit = baseSHA
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrEmptyFix) {
			t.Fatalf("got %v, want ErrEmptyFix", err)
		}
	})

	t.Run("empty fix from extractor", func(t *testing.T) {
		emptyExt := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
			return createpr.ExtractedFix{Repository: req.Repository, BaseCommit: req.BaseCommit, HeadCommit: req.HeadCommit}, nil
		})
		_, err := newStage(emptyExt, nil).Create(context.Background(), baseReq())
		if !errors.Is(err, createpr.ErrEmptyFix) {
			t.Fatalf("got %v, want ErrEmptyFix", err)
		}
	})

	t.Run("prompt statuses non-succeeded rejected", func(t *testing.T) {
		st := newStage(validChange, nil)
		for _, state := range []prompt.ExecutionState{
			prompt.StatePending, prompt.StateFailed, prompt.StateTimedOut, prompt.StateCancelled,
		} {
			_, err := st.CreateFromPrompt(context.Background(), baseReq(), prompt.Status{
				State:  state,
				Reason: "not done",
			})
			if !errors.Is(err, createpr.ErrFixNotReady) {
				t.Fatalf("state %s: got %v, want ErrFixNotReady", state, err)
			}
		}
	})

	t.Run("live agent tree unfinished or failed rejected", func(t *testing.T) {
		cases := []struct {
			name string
			tree *fakeAgentTree
		}{
			{
				name: "root running",
				tree: &fakeAgentTree{root: agent.Agent{ID: "agent-1", State: agent.StateRunning, Turns: 1}},
			},
			{
				name: "root idle error",
				tree: &fakeAgentTree{root: agent.Agent{ID: "agent-1", State: agent.StateIdle, Turns: 1, ResultStatus: transcript.StatusError}},
			},
			{
				name: "child still running",
				tree: &fakeAgentTree{
					root: agent.Agent{ID: "agent-1", State: agent.StateIdle, Turns: 1, ResultStatus: transcript.StatusSuccess},
					members: []agent.Agent{{
						ID: "child-1", Root: "agent-1", State: agent.StateWaitingInput,
					}},
				},
			},
		}
		for _, tc := range cases {
			tv, err := createpr.NewAgentTreeVerifier(tc.tree)
			if err != nil {
				t.Fatal(err)
			}
			_, err = newStage(validChange, tv).Create(context.Background(), baseReq())
			if !errors.Is(err, createpr.ErrFixNotReady) {
				t.Fatalf("%s: got %v, want ErrFixNotReady", tc.name, err)
			}
		}
	})

	t.Run("mismatched base commit", func(t *testing.T) {
		req := baseReq()
		req.Fix.BaseCommit = strings.Repeat("d", 40)
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("mismatched repository in extractor", func(t *testing.T) {
		wrongRepoExt := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
			return createpr.ExtractedFix{
				Repository: "other/repo",
				BaseCommit: req.BaseCommit,
				HeadCommit: req.HeadCommit,
				Changes:    []code.FileChange{{Path: "README.md", Content: []byte("x")}},
			}, nil
		})
		_, err := newStage(wrongRepoExt, nil).Create(context.Background(), baseReq())
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("mismatched changed files", func(t *testing.T) {
		req := baseReq()
		req.Fix.ChangedFiles = []string{"other.go"}
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("mismatched workspace evidence commit", func(t *testing.T) {
		req := baseReq()
		req.Fix.Evidence = []stage.Evidence{{
			Kind:       stage.EvidenceWorkspace,
			Title:      "Completed workspace fix",
			SourcePort: blueprint.PortFix,
			Commit:     strings.Repeat("e", 40),
			Path:       "/tmp/sbx",
		}}
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("missing base commit on forge", func(t *testing.T) {
		req := baseReq()
		missing := strings.Repeat("9", 40)
		req.Trigger.Commit = missing
		req.Fix.BaseCommit = missing
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("missing target branch on forge", func(t *testing.T) {
		req := baseReq()
		req.Config.TargetBranch = "does-not-exist"
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("forged default branch claim rejected", func(t *testing.T) {
		req := baseReq()
		req.Trigger.Branch = "develop"
		req.Trigger.DefaultBranch = true
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("got %v, want ErrMismatch", err)
		}
	})

	t.Run("never overwrite target branch", func(t *testing.T) {
		req := baseReq()
		req.Config.BranchPrefix = ""
		req.Fix.Branch = "main"
		_, err := newStage(validChange, nil).Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrInvalid) {
			t.Fatalf("got %v, want ErrInvalid", err)
		}
	})

	if f.gitPushCalls != 0 || f.prCreateCalls != 0 {
		t.Fatalf("rejected fixes must never push or create PRs: pushes=%d prCreates=%d", f.gitPushCalls, f.prCreateCalls)
	}
}

func TestRejectedAndUnsupportedWritesNeverCreatePR(t *testing.T) {
	validExt := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository: req.Repository,
			BaseCommit: req.BaseCommit,
			HeadCommit: req.HeadCommit,
			Changes:    []code.FileChange{{Path: "README.md", Mode: code.ModeFile, Content: []byte("fixed\n")}},
		}, nil
	})

	t.Run("forge rejects push via hook or branch protection", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		f.installRejectHook("branch protection: signed commits required")
		baseSHA := f.baseCommit()

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix deploy",
				Branch:     "local-fix",
				BaseCommit: baseSHA,
				HeadCommit: strings.Repeat("a", 40),
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrBranchRejected) || !errors.Is(err, code.ErrRejected) {
			t.Fatalf("got %v, want ErrBranchRejected wrapping code.ErrRejected", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || pubErr.BranchCreated || pubErr.SourceBranch != "flow/fix/run-42-pr" {
			t.Fatalf("unexpected PublishError: %+v", pubErr)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("PR must not be created after rejected push, got %d calls", f.prCreateCalls)
		}
	})

	t.Run("source without Git remote is unsupported", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", false)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix",
				Branch:     "local-fix",
				BaseCommit: baseSHA,
				HeadCommit: strings.Repeat("a", 40),
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrUnsupported) {
			t.Fatalf("got %v, want ErrUnsupported", err)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR calls, got %d", f.prCreateCalls)
		}
	})

	t.Run("connector AllowGitPush disabled returns 404 and skips PR", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		f.gitHook = func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if strings.Contains(r.URL.RawQuery, "git-receive-pack") || strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
				writeJSON(w, http.StatusNotFound, map[string]string{"message": "git push disabled"})
				return
			}
			next.ServeHTTP(w, r)
		}
		baseSHA := f.baseCommit()
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix",
				Branch:     "local-fix",
				BaseCommit: baseSHA,
				HeadCommit: strings.Repeat("a", 40),
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrBranchRejected) || !errors.Is(err, forgehttp.ErrNotFound) {
			t.Fatalf("got %v, want ErrBranchRejected + forgehttp.ErrNotFound", err)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR calls, got %d", f.prCreateCalls)
		}
	})

	t.Run("sha256 repository unsupported", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}
		sha256Base := strings.Repeat("1", 64)
		sha256Head := strings.Repeat("2", 64)
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", sha256Base)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix",
				Branch:     "local-fix",
				BaseCommit: sha256Base,
				HeadCommit: sha256Head,
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrUnsupported) {
			t.Fatalf("got %v, want ErrUnsupported", err)
		}
	})

	t.Run("existing unrelated branch is never overwritten", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		foreignSHA := f.commitOnBare(baseSHA, "unrelated work", map[string]string{"README.md": "foreign\n"})
		f.createBranch("flow/fix/run-42-pr", foreignSHA)

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix",
				Branch:     "local-fix",
				BaseCommit: baseSHA,
				HeadCommit: strings.Repeat("a", 40),
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrBranchConflict) {
			t.Fatalf("got %v, want ErrBranchConflict", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || pubErr.ExistingCommit != foreignSHA || pubErr.SourceBranch != "flow/fix/run-42-pr" {
			t.Fatalf("unexpected PublishError: %+v", pubErr)
		}
		if got := f.revParse("refs/heads/flow/fix/run-42-pr"); got != foreignSHA {
			t.Fatalf("foreign branch overwritten: got %s, want %s", got, foreignSHA)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR calls, got %d", f.prCreateCalls)
		}
	})

	t.Run("workload output truncation fails with ErrTooLarge", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		broker := &fakeWorkloadBroker{forceTruncate: true}
		ext, err := createpr.NewWorkloadExtractor(broker, createpr.WorkloadExtractorOptions{
			WorkDir: func(createpr.ExtractRequest) (string, error) { return "/tmp/sbx", nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: ext,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		_, err = st.Create(context.Background(), stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{BranchPrefix: "flow/fix/"},
			Fix: stage.FixResult{
				SandboxID:  "sbx-1",
				Summary:    "Fix",
				Branch:     "local-fix",
				BaseCommit: baseSHA,
				HeadCommit: strings.Repeat("a", 40),
			},
			Trigger: trig,
		})
		if !errors.Is(err, createpr.ErrTooLarge) {
			t.Fatalf("got %v, want ErrTooLarge", err)
		}
		if f.gitPushCalls != 0 || f.prCreateCalls != 0 {
			t.Fatalf("expected no forge writes on ErrTooLarge")
		}
	})
}

func TestRepeatedAndUncertainOutcomesAvoidDuplicates(t *testing.T) {
	validExt := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository: req.Repository,
			BaseCommit: req.BaseCommit,
			HeadCommit: req.HeadCommit,
			Changes:    []code.FileChange{{Path: "README.md", Mode: code.ModeFile, Content: []byte("fixed\n")}},
		}, nil
	})

	makeReq := func(baseSHA string) stage.CreatePRRequest {
		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		return stage.CreatePRRequest{
			Run:    run,
			NodeID: "pr",
			Config: blueprint.CreatePRConfig{
				Title:        "fix: deployment",
				BranchPrefix: "flow/fix/",
				Draft:        true,
			},
			Fix: stage.FixResult{
				SandboxID:    "sbx-1",
				Summary:      "Fix deploy",
				Branch:       "local-fix",
				BaseCommit:   baseSHA,
				HeadCommit:   strings.Repeat("a", 40),
				ChangedFiles: []string{"README.md"},
			},
			Trigger: trig,
		}
	}

	t.Run("repeated Create reuses branch and open PR without duplicating", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := makeReq(f.baseCommit())
		first, err := st.Create(context.Background(), req)
		if err != nil {
			t.Fatalf("first Create: %v", err)
		}
		second, err := st.Create(context.Background(), req)
		if err != nil {
			t.Fatalf("second Create: %v", err)
		}
		if first != second {
			t.Fatalf("repeated Create differed: first=%+v second=%+v", first, second)
		}
		if f.gitPushCalls != 1 || f.prCreateCalls != 1 {
			t.Fatalf("expected 1 push and 1 PR create, got pushes=%d prCreates=%d", f.gitPushCalls, f.prCreateCalls)
		}
	})

	t.Run("uncertain push that landed recovers cleanly on retry without duplicating", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		var dropped atomic.Bool
		f.gitHook = func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") && !dropped.Swap(true) {
				// Apply the push on the backend, then simulate a 502 drop so forge-code cannot see the reply.
				rec := httptest.NewRecorder()
				next.ServeHTTP(rec, r)
				writeJSON(w, http.StatusBadGateway, map[string]string{"message": "upstream drop after receive"})
				return
			}
			// Also fail forge-code's immediate recovery advertise during the outage.
			if dropped.Load() && r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "git-receive-pack") {
				writeJSON(w, http.StatusBadGateway, map[string]string{"message": "temporary outage"})
				return
			}
			next.ServeHTTP(w, r)
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := makeReq(f.baseCommit())
		_, err = st.Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrBranchUncertain) {
			t.Fatalf("first Create got %v, want ErrBranchUncertain", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || !pubErr.BranchUncertain || pubErr.SourceBranch != "flow/fix/run-42-pr" || pubErr.Repository != "acme/app" {
			t.Fatalf("PublishError missing identity: %+v", pubErr)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("PR must not be opened on uncertain branch outcome, got %d calls", f.prCreateCalls)
		}

		// Outage clears; retry detects the already-landed matching branch and opens PR once without re-pushing.
		f.mu.Lock()
		f.gitHook = nil
		f.mu.Unlock()

		proposal, err := st.Create(context.Background(), req)
		if err != nil {
			t.Fatalf("retry Create: %v", err)
		}
		if proposal.Number != 1 || f.gitPushCalls != 1 || f.prCreateCalls != 1 {
			t.Fatalf("unexpected retry outcome: proposal=%+v pushes=%d prCreates=%d", proposal, f.gitPushCalls, f.prCreateCalls)
		}
	})

	t.Run("uncertain push that did not land succeeds cleanly on retry", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		var failedOnce atomic.Bool
		f.gitHook = func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") && !failedOnce.Swap(true) {
				writeJSON(w, http.StatusBadGateway, map[string]string{"message": "upstream drop before receive"})
				return
			}
			next.ServeHTTP(w, r)
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := makeReq(f.baseCommit())
		if _, err := st.Create(context.Background(), req); !errors.Is(err, createpr.ErrBranchUncertain) {
			t.Fatalf("got %v, want ErrBranchUncertain", err)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR calls, got %d", f.prCreateCalls)
		}

		proposal, err := st.Create(context.Background(), req)
		if err != nil {
			t.Fatalf("retry Create: %v", err)
		}
		if proposal.Number != 1 || f.prCreateCalls != 1 {
			t.Fatalf("unexpected retry outcome: %+v prCreates=%d", proposal, f.prCreateCalls)
		}
	})

	t.Run("PR failure after branch created preserves full branch identity", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		f.prCreateHook = func(w http.ResponseWriter, _ *http.Request, _ map[string]any, _ func() recordedPR) bool {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "pull requests disabled"})
			return true
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := makeReq(f.baseCommit())
		_, err = st.Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrProposalFailed) || !errors.Is(err, forgehttp.ErrForbidden) {
			t.Fatalf("got %v, want ErrProposalFailed + ErrForbidden", err)
		}

		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) {
			t.Fatalf("expected *PublishError, got %T", err)
		}
		publishedSHA := f.revParse("refs/heads/flow/fix/run-42-pr")
		if !pubErr.BranchCreated || pubErr.Stage != "proposal" || pubErr.Connection != "conn-1" ||
			pubErr.Repository != "acme/app" || pubErr.SourceBranch != "flow/fix/run-42-pr" ||
			pubErr.BranchRef != "refs/heads/flow/fix/run-42-pr" || pubErr.HeadCommit != publishedSHA {
			t.Fatalf("PublishError missing created-branch identity: %+v (ref=%s)", pubErr, publishedSHA)
		}
	})

	t.Run("uncertain PR create that landed recovers immediately without duplicating", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		f.prCreateHook = func(w http.ResponseWriter, _ *http.Request, _ map[string]any, create func() recordedPR) bool {
			_ = create()
			writeJSON(w, http.StatusBadGateway, map[string]string{"message": "drop after PR created"})
			return true
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		proposal, err := st.Create(context.Background(), makeReq(f.baseCommit()))
		if err != nil {
			t.Fatalf("expected recovery from uncertain PR create, got %v", err)
		}
		if proposal.Number != 1 || f.prCreateCalls != 1 || len(f.prs) != 1 {
			t.Fatalf("unexpected recovery state: proposal=%+v creates=%d stored=%d", proposal, f.prCreateCalls, len(f.prs))
		}
	})

	t.Run("conflicting open PR at different head commit is rejected", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		f.prs = append(f.prs, recordedPR{
			Number:       99,
			Title:        "existing",
			SourceBranch: "flow/fix/run-42-pr",
			TargetBranch: "main",
			HeadCommit:   strings.Repeat("f", 40),
			State:        "open",
			WebURL:       "https://forge.example/acme/app/pull/99",
		})

		_, err = st.Create(context.Background(), makeReq(baseSHA))
		if !errors.Is(err, createpr.ErrProposalConflict) {
			t.Fatalf("got %v, want ErrProposalConflict", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || pubErr.ProposalNumber != 99 || !pubErr.BranchCreated {
			t.Fatalf("unexpected PublishError: %+v", pubErr)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR create calls on conflict, got %d", f.prCreateCalls)
		}
	})

	t.Run("uncertain PR create that did not land preserves branch identity and succeeds on retry", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		var failedOnce atomic.Bool
		f.prCreateHook = func(w http.ResponseWriter, _ *http.Request, _ map[string]any, _ func() recordedPR) bool {
			if !failedOnce.Swap(true) {
				writeJSON(w, http.StatusBadGateway, map[string]string{"message": "drop before PR created"})
				return true
			}
			return false
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		req := makeReq(f.baseCommit())
		_, err = st.Create(context.Background(), req)
		if !errors.Is(err, createpr.ErrProposalUncertain) {
			t.Fatalf("first Create got %v, want ErrProposalUncertain", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || !pubErr.BranchCreated || pubErr.SourceBranch != "flow/fix/run-42-pr" || pubErr.HeadCommit == "" {
			t.Fatalf("PublishError missing branch identity: %+v", pubErr)
		}

		proposal, err := st.Create(context.Background(), req)
		if err != nil {
			t.Fatalf("retry Create: %v", err)
		}
		if proposal.Number != 1 || f.gitPushCalls != 1 || len(f.prs) != 1 {
			t.Fatalf("expected 1 push and 1 PR after retry: proposal=%+v pushes=%d prs=%d", proposal, f.gitPushCalls, len(f.prs))
		}
	})

	t.Run("concurrent stale push race with foreign commit fails without creating PR", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		foreignSHA := f.commitOnBare(baseSHA, "concurrent foreign commit", map[string]string{"README.md": "other\n"})

		var raced atomic.Bool
		f.gitHook = func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "git-receive-pack") && !raced.Swap(true) {
				// Simulate another writer creating the branch right after Create's Resolve check.
				f.createBranch("flow/fix/run-42-pr", foreignSHA)
			}
			next.ServeHTTP(w, r)
		}

		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: validExt,
		})
		if err != nil {
			t.Fatal(err)
		}

		_, err = st.Create(context.Background(), makeReq(baseSHA))
		if !errors.Is(err, createpr.ErrBranchConflict) || !errors.Is(err, code.ErrStale) {
			t.Fatalf("got %v, want ErrBranchConflict + code.ErrStale", err)
		}
		var pubErr *createpr.PublishError
		if !errors.As(err, &pubErr) || pubErr.ExistingCommit != foreignSHA {
			t.Fatalf("unexpected PublishError: %+v", pubErr)
		}
		if f.prCreateCalls != 0 {
			t.Fatalf("expected 0 PR create calls on stale conflict, got %d", f.prCreateCalls)
		}
	})
}

func TestCreateFromPromptAndWorkloadEdgeCases(t *testing.T) {
	t.Run("CreateFromPrompt succeeds when status succeeded and populates empty Fix", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		workDir, headSHA := prepareSandboxFix(t, f, baseSHA, "forge-flows/fix/from-prompt")

		ext, err := createpr.NewWorkloadExtractor(&fakeWorkloadBroker{}, createpr.WorkloadExtractorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		st, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: ext,
		})
		if err != nil {
			t.Fatal(err)
		}

		run, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		fix := makeFixResult("sbx-1", workDir, "forge-flows/fix/from-prompt", baseSHA, headSHA,
			[]string{"README.md", "cmd/app/main.go", "main-link.go", "scripts/check.sh"})

		proposal, err := st.CreateFromPrompt(context.Background(), stage.CreatePRRequest{
			Run:     run,
			NodeID:  "pr",
			Config:  blueprint.CreatePRConfig{BranchPrefix: "flow/from-prompt/"},
			Trigger: trig,
		}, prompt.Status{
			State: prompt.StateSucceeded,
			Fix:   &fix,
		})
		if err != nil {
			t.Fatalf("CreateFromPrompt: %v", err)
		}
		if proposal.Number != 1 {
			t.Fatalf("unexpected proposal: %+v", proposal)
		}
	})

	t.Run("WorkloadExtractor rejects empty commit and mismatched fix branch inside sandbox", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		workDir := f.cloneSandbox(baseSHA)
		f.runGit(workDir, "checkout", "-q", "-B", "fix/empty")
		f.runGit(workDir, "-c", "user.name=agent", "-c", "user.email=agent@local", "commit", "-q", "--allow-empty", "-m", "empty")
		emptyHead := strings.TrimSpace(f.runGit(workDir, "rev-parse", "HEAD"))

		ext, err := createpr.NewWorkloadExtractor(&fakeWorkloadBroker{}, createpr.WorkloadExtractorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ext.Extract(context.Background(), createpr.ExtractRequest{
			BaseCommit: baseSHA,
			HeadCommit: emptyHead,
			FixBranch:  "fix/empty",
			SandboxID:  "sbx-1",
			WorkDir:    workDir,
		})
		if !errors.Is(err, createpr.ErrEmptyFix) {
			t.Fatalf("empty sandbox commit: got %v, want ErrEmptyFix", err)
		}

		// Advance branch so refs/heads/fix/empty no longer matches emptyHead.
		if err := os.WriteFile(filepath.Join(workDir, "extra.txt"), []byte("hi\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.runGit(workDir, "add", "extra.txt")
		f.runGit(workDir, "-c", "user.name=agent", "-c", "user.email=agent@local", "commit", "-q", "-m", "extra")
		_, err = ext.Extract(context.Background(), createpr.ExtractRequest{
			BaseCommit: baseSHA,
			HeadCommit: emptyHead,
			FixBranch:  "fix/empty",
			SandboxID:  "sbx-1",
			WorkDir:    workDir,
		})
		if !errors.Is(err, createpr.ErrMismatch) {
			t.Fatalf("mismatched fix branch: got %v, want ErrMismatch", err)
		}
	})
}

func TestRunnerIntegration(t *testing.T) {
	bp := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "deploy-autofix",
		Nodes: []blueprint.Node{
			{
				ID:   "trig",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event: "forge.pipeline.completed",
				},
			},
			{
				ID:      "sbx",
				Kind:    blueprint.KindSandbox,
				Sandbox: &blueprint.SandboxConfig{Image: "sandbox:latest"},
			},
			{
				ID:     "fix",
				Kind:   blueprint.KindPrompt,
				Prompt: &blueprint.PromptConfig{Prompt: "Fix the build"},
			},
			{
				ID:   "pr",
				Kind: blueprint.KindCreatePR,
				CreatePR: &blueprint.CreatePRConfig{
					Title:           "fix: automated deploy fix",
					BranchPrefix:    "flow/deploy/",
					Draft:           true,
					IncludeEvidence: true,
				},
			},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "trig", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "sbx", Port: blueprint.PortTrigger}},
			{From: blueprint.Endpoint{Node: "sbx", Port: blueprint.PortSandbox}, To: blueprint.Endpoint{Node: "fix", Port: blueprint.PortSandbox}},
			{From: blueprint.Endpoint{Node: "fix", Port: blueprint.PortFix}, To: blueprint.Endpoint{Node: "pr", Port: blueprint.PortFix}},
		},
	}

	t.Run("successful tree produces verified PR", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		workDir, headSHA := prepareSandboxFix(t, f, baseSHA, "forge-flows/fix/runner")

		broker := &fakeWorkloadBroker{}
		ext, err := createpr.NewWorkloadExtractor(broker, createpr.WorkloadExtractorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		prStage, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: ext,
		})
		if err != nil {
			t.Fatal(err)
		}

		r := runner.New(runner.Handlers{
			Trigger: triggerFunc(func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
				return req.Event, nil
			}),
			Sandbox: sandboxFuncs{
				prepare: func(_ context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
					return stage.SandboxRef{
						ID:         "sbx-1",
						WorkDir:    workDir,
						Repository: req.Trigger.Repository,
						BaseBranch: req.Trigger.Branch,
						BaseCommit: req.Trigger.Commit,
					}, nil
				},
			},
			Prompt: promptFunc(func(_ context.Context, req stage.PromptRequest) (stage.FixResult, error) {
				return makeFixResult(req.Sandbox.ID, workDir, "forge-flows/fix/runner", baseSHA, headSHA,
					[]string{"README.md", "cmd/app/main.go", "main-link.go", "scripts/check.sh"}), nil
			}),
			CreatePR: prStage,
		}, runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatal(err)
		}
		_, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		results, err := r.Deliver(context.Background(), *trig)
		if err != nil || len(results) != 1 {
			t.Fatalf("Deliver: results=%d err=%v", len(results), err)
		}
		snap := results[0].Snapshot
		if snap.Status != runner.RunSucceeded {
			t.Fatalf("Run status = %s, err=%s", snap.Status, snap.Error)
		}
		prop, ok := snap.Proposal()
		if !ok || prop.Number != 1 || prop.WebURL == "" {
			t.Fatalf("unexpected run proposal: ok=%v prop=%+v", ok, prop)
		}
	})

	t.Run("unfinished or failed prompt skips create_pr", func(t *testing.T) {
		f := newFakeForge(t, forgeauth.GitHub, "acme/app", "main")
		baseSHA := f.baseCommit()
		ext := createpr.ExtractorFunc(func(context.Context, createpr.ExtractRequest) (createpr.ExtractedFix, error) {
			t.Fatal("extractor must not run when prompt failed")
			return createpr.ExtractedFix{}, nil
		})
		prStage, err := createpr.New(createpr.Options{
			Sources:   createpr.StaticSources(f.source("conn-1", true)),
			Extractor: ext,
		})
		if err != nil {
			t.Fatal(err)
		}

		r := runner.New(runner.Handlers{
			Trigger: triggerFunc(func(_ context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
				return req.Event, nil
			}),
			Sandbox: sandboxFuncs{
				prepare: func(_ context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
					return stage.SandboxRef{ID: "sbx-1", WorkDir: "/tmp/sbx", Repository: req.Trigger.Repository, BaseCommit: baseSHA}, nil
				},
			},
			Prompt: promptFunc(func(_ context.Context, _ stage.PromptRequest) (stage.FixResult, error) {
				return stage.FixResult{}, runner.Pending("waiting for sub-agents")
			}),
			CreatePR: prStage,
		}, runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatal(err)
		}
		_, trig := baseRunAndTrigger("conn-1", "acme/app", "main", baseSHA)
		results, err := r.Deliver(context.Background(), *trig)
		if err != nil || len(results) != 1 {
			t.Fatalf("Deliver: %v", err)
		}
		if results[0].Snapshot.Status != runner.RunWaiting || f.gitPushCalls != 0 || f.prCreateCalls != 0 {
			t.Fatalf("pending prompt must not invoke create_pr: status=%s pushes=%d prs=%d",
				results[0].Snapshot.Status, f.gitPushCalls, f.prCreateCalls)
		}

		tr, err := r.FailStage(context.Background(), results[0].RunID, "fix", errors.New("agent tree failed"))
		if err != nil {
			t.Fatalf("FailStage: %v", err)
		}
		if tr.Snapshot.Status != runner.RunFailed || f.gitPushCalls != 0 || f.prCreateCalls != 0 {
			t.Fatalf("failed prompt must not invoke create_pr: status=%s pushes=%d prs=%d",
				tr.Snapshot.Status, f.gitPushCalls, f.prCreateCalls)
		}
	})
}

type triggerFunc func(context.Context, stage.TriggerRequest) (stage.TriggerContext, error)

func (f triggerFunc) Resolve(ctx context.Context, req stage.TriggerRequest) (stage.TriggerContext, error) {
	return f(ctx, req)
}

type sandboxFuncs struct {
	prepare func(context.Context, stage.SandboxRequest) (stage.SandboxRef, error)
}

func (s sandboxFuncs) Prepare(ctx context.Context, req stage.SandboxRequest) (stage.SandboxRef, error) {
	return s.prepare(ctx, req)
}

func (s sandboxFuncs) Release(context.Context, stage.Run, stage.SandboxRef) error {
	return nil
}

type promptFunc func(context.Context, stage.PromptRequest) (stage.FixResult, error)

func (f promptFunc) Execute(ctx context.Context, req stage.PromptRequest) (stage.FixResult, error) {
	return f(ctx, req)
}

func TestNewValidation(t *testing.T) {
	validSources := createpr.StaticSources()
	validExt := createpr.ExtractorFunc(func(context.Context, createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{}, nil
	})
	if _, err := createpr.New(createpr.Options{Extractor: validExt}); !errors.Is(err, createpr.ErrInvalid) {
		t.Fatalf("missing Sources: got %v, want ErrInvalid", err)
	}
	if _, err := createpr.New(createpr.Options{Sources: validSources}); !errors.Is(err, createpr.ErrInvalid) {
		t.Fatalf("missing Extractor: got %v, want ErrInvalid", err)
	}
	if _, err := createpr.New(createpr.Options{
		Sources:             validSources,
		Extractor:           validExt,
		DefaultBranchPrefix: "bad..prefix",
	}); !errors.Is(err, createpr.ErrInvalid) {
		t.Fatalf("bad DefaultBranchPrefix: got %v, want ErrInvalid", err)
	}
	if _, err := createpr.New(createpr.Options{
		Sources:   validSources,
		Extractor: validExt,
		Author:    code.Signature{Name: "bad<name>", Email: "a@b.c", When: time.Now()},
	}); !errors.Is(err, createpr.ErrInvalid) {
		t.Fatalf("bad Author: got %v, want ErrInvalid", err)
	}
}
