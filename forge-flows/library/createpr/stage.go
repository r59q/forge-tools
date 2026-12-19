package createpr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-changes/library/changes"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-flows/library/prompt"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

// Stage implements stage.CreatePRStage by verifying the triggering repository
// and base revision, publishing a completed fix onto a distinct source branch
// via forge-code and opening a pull request via forge-changes.
//
// Stage is immutable after construction and safe for concurrent use when its
// SourceProvider, ChangeExtractor and TreeVerifier are concurrency-safe.
type Stage struct {
	sources             SourceProvider
	extractor           ChangeExtractor
	treeVerifier        TreeVerifier
	author              code.Signature
	committer           code.Signature
	defaultBranchPrefix string
	maxWriteBytes       int64
	maxDescriptionBytes int
	now                 func() time.Time
}

var _ stage.CreatePRStage = (*Stage)(nil)

// New validates opts and returns a createpr Stage.
func New(opts Options) (*Stage, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}

	author := opts.Author
	if author == (code.Signature{}) {
		author = code.Signature{Name: DefaultAuthorName, Email: DefaultAuthorEmail}
	}

	prefix := strings.TrimSpace(opts.DefaultBranchPrefix)

	maxWrite := opts.MaxWriteBytes
	if maxWrite == 0 {
		maxWrite = DefaultMaxWriteBytes
	}

	maxDesc := opts.MaxDescriptionBytes
	if maxDesc == 0 {
		maxDesc = DefaultMaxDescriptionBytes
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &Stage{
		sources:             opts.Sources,
		extractor:           opts.Extractor,
		treeVerifier:        opts.TreeVerifier,
		author:              author,
		committer:           opts.Committer,
		defaultBranchPrefix: prefix,
		maxWriteBytes:       maxWrite,
		maxDescriptionBytes: maxDesc,
		now:                 nowFn,
	}, nil
}

// CreateFromPrompt verifies that status represents a completed, successful
// prompt tree with a fix result matching req before publishing the branch and
// opening the pull request. Absent, pending, failed, timed-out or cancelled
// trees fail with ErrFixNotReady without contacting the forge.
func (s *Stage) CreateFromPrompt(
	ctx context.Context,
	req stage.CreatePRRequest,
	status prompt.Status,
) (stage.ProposalRef, error) {
	if err := validatePromptStatus(&req, status); err != nil {
		return stage.ProposalRef{}, err
	}

	return s.Create(ctx, req)
}

// Create implements stage.CreatePRStage.
func (s *Stage) Create(ctx context.Context, req stage.CreatePRRequest) (stage.ProposalRef, error) {
	if err := ctx.Err(); err != nil {
		return stage.ProposalRef{}, err
	}

	res, err := s.validateRequest(req)
	if err != nil {
		return stage.ProposalRef{}, err
	}
	if s.treeVerifier != nil {
		if err := s.treeVerifier.VerifyTree(ctx, req); err != nil {
			return stage.ProposalRef{}, err
		}
	}

	src, codeClient, changesClient, err := s.openClients(ctx, res.connection)
	if err != nil {
		return stage.ProposalRef{}, err
	}

	repoRef := code.RepositoryRef{Source: src.ID, Repository: res.repo}
	baseCommitObj, err := verifyForgeBaseAndTarget(ctx, codeClient, repoRef, req, res)
	if err != nil {
		return stage.ProposalRef{}, err
	}

	ext, err := s.extractChanges(ctx, req, res)
	if err != nil {
		return stage.ProposalRef{}, err
	}

	title, err := renderTitle(req)
	if err != nil {
		return stage.ProposalRef{}, err
	}

	commitMsg := renderCommitMessage(req, res, ext, title)
	author, committer := s.resolveSignatures(req, ext)

	publishedCommit, changedPaths, err := s.publishBranch(
		ctx, codeClient, repoRef, req.Fix, res, baseCommitObj, ext, commitMsg, author, committer,
	)
	if err != nil {
		return stage.ProposalRef{}, err
	}

	desc := renderDescription(req, res, changedPaths, s.maxDescriptionBytes)
	return openOrReuseProposal(ctx, changesClient, src.ID, res, publishedCommit, title, desc, req.Config.Draft)
}

func (s *Stage) openClients(ctx context.Context, connID string) (Source, *code.Client, *changes.Client, error) {
	sources, err := s.sources(ctx)
	if err != nil {
		return Source{}, nil, nil, fmt.Errorf("createpr: load connector sources: %w", err)
	}

	var src Source
	found := false
	for _, item := range sources {
		if item.ID == connID {
			src = item
			found = true
			break
		}
	}
	if !found {
		return Source{}, nil, nil, fmt.Errorf("%w: connection %q is not available in connector scope", ErrMismatch, connID)
	}
	if src.Session == nil || src.Session.Client == nil {
		return Source{}, nil, nil, fmt.Errorf("%w: source %q has no open session", ErrInvalid, connID)
	}
	if src.Git == nil {
		return Source{}, nil, nil, fmt.Errorf("%w: source %q has no Git remote for branch writes: %w",
			ErrUnsupported, connID, code.ErrUnsupported)
	}

	codeClient, err := code.NewWithLimits(
		code.Limits{MaxWriteBytes: s.maxWriteBytes},
		code.Source{ID: src.ID, Session: src.Session, Git: src.Git},
	)
	if err != nil {
		return Source{}, nil, nil, fmt.Errorf("createpr: create forge-code client: %w", err)
	}

	changesClient, err := changes.New(changes.Source{ID: src.ID, Session: src.Session})
	if err != nil {
		return Source{}, nil, nil, fmt.Errorf("createpr: create forge-changes client: %w", err)
	}

	return src, codeClient, changesClient, nil
}

func verifyForgeBaseAndTarget(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	req stage.CreatePRRequest,
	res resolvedRequest,
) (code.Commit, error) {
	caps, err := codeClient.Capabilities(repoRef.Source)
	if err != nil {
		return code.Commit{}, fmt.Errorf("createpr: inspect forge-code capabilities: %w", err)
	}
	if !caps.Writes {
		return code.Commit{}, fmt.Errorf("%w: source %q does not support forge-code writes", ErrUnsupported, repoRef.Source)
	}

	targetRef := "refs/heads/" + res.targetBranch
	if _, err := codeClient.Resolve(ctx, repoRef, targetRef); err != nil {
		if errors.Is(err, code.ErrRevisionNotFound) {
			return code.Commit{}, fmt.Errorf("%w: target branch %q not found in %q: %w", ErrMismatch, res.targetBranch, res.repo, err)
		}
		return code.Commit{}, fmt.Errorf("createpr: resolve target branch %q: %w", res.targetBranch, err)
	}

	if req.Trigger.DefaultBranch && strings.TrimSpace(req.Config.TargetBranch) == "" {
		headRes, headErr := codeClient.Resolve(ctx, repoRef, "HEAD")
		if headErr == nil && headRes.Ref != "" && headRes.Ref != targetRef {
			return code.Commit{}, fmt.Errorf("%w: trigger branch %q does not match repository default branch %q",
				ErrMismatch, res.targetBranch, strings.TrimPrefix(headRes.Ref, "refs/heads/"))
		}
		if headErr != nil && !errors.Is(headErr, code.ErrUnsupported) {
			return code.Commit{}, fmt.Errorf("createpr: verify default branch on %q: %w", res.repo, headErr)
		}
	}

	baseObj, err := codeClient.Commit(ctx, repoRef, res.baseCommit)
	if err != nil {
		if errors.Is(err, code.ErrRevisionNotFound) {
			return code.Commit{}, fmt.Errorf("%w: base commit %s not found in %q: %w", ErrMismatch, res.baseCommit, res.repo, err)
		}
		return code.Commit{}, fmt.Errorf("createpr: verify base commit %s: %w", res.baseCommit, err)
	}

	return baseObj, nil
}

func (s *Stage) extractChanges(
	ctx context.Context,
	req stage.CreatePRRequest,
	res resolvedRequest,
) (ExtractedFix, error) {
	ext, err := s.extractor.Extract(ctx, ExtractRequest{
		Run:        req.Run,
		NodeID:     req.NodeID,
		Repository: res.repo,
		BaseCommit: res.baseCommit,
		HeadCommit: res.fixHeadCommit,
		FixBranch:  res.fixBranch,
		SandboxID:  req.Fix.SandboxID,
		WorkDir:    res.workDir,
		Fix:        req.Fix,
		MaxBytes:   s.maxWriteBytes,
	})
	if err != nil {
		return ExtractedFix{}, err
	}
	if err := validateExtractedFix(res, req.Fix, ext, s.maxWriteBytes); err != nil {
		return ExtractedFix{}, err
	}

	return ext, nil
}
