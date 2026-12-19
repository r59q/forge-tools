package createpr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-changes/library/changes"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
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

func (s *Stage) openClients(ctx context.Context, connID string) (Source, CodeClient, ChangesClient, error) {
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

func (s *Stage) publishBranch(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	fix stage.FixResult,
	res resolvedRequest,
	baseObj code.Commit,
	ext ExtractedFix,
	commitMsg string,
	author, committer code.Signature,
) (code.OID, []string, error) {
	branchRef := "refs/heads/" + res.sourceBranch
	if res.sourceBranch == res.targetBranch || branchRef == "refs/heads/"+res.targetBranch {
		return "", nil, fmt.Errorf("%w: refusing to overwrite target branch %q", ErrInvalid, res.targetBranch)
	}

	var changedPaths []string
	var err error
	if ext.PublishedOnForge {
		changedPaths, err = verifyPublishedCommitOnForge(ctx, codeClient, repoRef, fix, res)
		if err != nil {
			return "", nil, err
		}
	} else {
		changedPaths = changePaths(ext.Changes)
	}

	existing, err := codeClient.Resolve(ctx, repoRef, branchRef)
	if err == nil {
		matched, checkErr := existingBranchMatches(
			ctx, codeClient, repoRef, res, ext, commitMsg, author, changedPaths, existing.Commit,
		)
		if checkErr != nil {
			return "", nil, branchPublishError(res, branchRef, "", string(existing.Commit), false, true, ErrBranchUncertain, checkErr)
		}
		if matched {
			return existing.Commit, changedPaths, nil
		}
		return "", nil, branchPublishError(res, branchRef, "", string(existing.Commit), false, false, ErrBranchConflict, nil)
	}
	if !errors.Is(err, code.ErrRevisionNotFound) {
		return "", nil, branchPublishError(res, branchRef, "", "", false, true, ErrBranchUncertain, err)
	}

	published, pushErr := pushBranchUpdate(ctx, codeClient, repoRef, res, branchRef, baseObj, ext, commitMsg, author, committer)
	if pushErr == nil {
		return published, changedPaths, nil
	}

	return s.handlePushError(ctx, codeClient, repoRef, res, branchRef, ext, commitMsg, author, changedPaths, pushErr)
}

func pushBranchUpdate(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	res resolvedRequest,
	branchRef string,
	baseObj code.Commit,
	ext ExtractedFix,
	commitMsg string,
	author, committer code.Signature,
) (code.OID, error) {
	if ext.PublishedOnForge {
		headOID := code.OID(res.fixHeadCommit)
		err := codeClient.UpdateRefs(ctx, repoRef, code.RefUpdate{
			Name: branchRef,
			Old:  code.ZeroOID,
			New:  headOID,
		})
		return headOID, err
	}

	sortedChanges := slices.Clone(ext.Changes)
	slices.SortFunc(sortedChanges, func(a, b code.FileChange) int {
		return strings.Compare(a.Path, b.Path)
	})

	created, err := codeClient.CreateCommit(ctx, repoRef, code.NewCommit{
		Parents:   []code.OID{code.OID(res.baseCommit)},
		Changes:   sortedChanges,
		Author:    author,
		Committer: committer,
		Message:   commitMsg,
		Ref:       branchRef,
		Old:       code.ZeroOID,
	})
	if err != nil {
		return "", err
	}
	if baseObj.Tree != "" && created.Tree != "" && created.Tree == baseObj.Tree {
		return "", branchPublishError(res, branchRef, string(created.ID), "", true, false, ErrEmptyFix, nil)
	}

	return created.ID, nil
}

func (s *Stage) handlePushError(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	res resolvedRequest,
	branchRef string,
	ext ExtractedFix,
	commitMsg string,
	author code.Signature,
	changedPaths []string,
	pushErr error,
) (code.OID, []string, error) {
	var pubErr *PublishError
	if errors.As(pushErr, &pubErr) {
		return "", nil, pushErr
	}

	if errors.Is(pushErr, code.ErrStale) {
		return recoverStaleBranch(ctx, codeClient, repoRef, res, branchRef, ext, commitMsg, author, changedPaths, pushErr)
	}

	sentinel, uncertain := classifyPushError(pushErr)
	return "", nil, branchPublishError(res, branchRef, "", "", false, uncertain, sentinel, pushErr)
}

func recoverStaleBranch(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	res resolvedRequest,
	branchRef string,
	ext ExtractedFix,
	commitMsg string,
	author code.Signature,
	changedPaths []string,
	pushErr error,
) (code.OID, []string, error) {
	existing, err := codeClient.Resolve(ctx, repoRef, branchRef)
	if err != nil {
		return "", nil, branchPublishError(res, branchRef, "", "", false, true, ErrBranchUncertain, pushErr)
	}

	matched, checkErr := existingBranchMatches(
		ctx, codeClient, repoRef, res, ext, commitMsg, author, changedPaths, existing.Commit,
	)
	if checkErr != nil {
		return "", nil, branchPublishError(res, branchRef, "", string(existing.Commit), false, true, ErrBranchUncertain, checkErr)
	}
	if matched {
		return existing.Commit, changedPaths, nil
	}

	return "", nil, branchPublishError(res, branchRef, "", string(existing.Commit), false, false, ErrBranchConflict, pushErr)
}

func classifyPushError(err error) (sentinel error, uncertain bool) {
	switch {
	case errors.Is(err, code.ErrRejected):
		return ErrBranchRejected, false
	case errors.Is(err, code.ErrUnsupported):
		return ErrUnsupported, false
	case errors.Is(err, code.ErrTooLarge):
		return ErrTooLarge, false
	case errors.Is(err, code.ErrInvalid), errors.Is(err, code.ErrPathNotFound):
		return ErrInvalid, false
	}

	var fe *forgehttp.Error
	if errors.As(err, &fe) && fe.StatusCode < http.StatusInternalServerError {
		return ErrBranchRejected, false
	}

	return ErrBranchUncertain, true
}

func verifyPublishedCommitOnForge(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	fix stage.FixResult,
	res resolvedRequest,
) ([]string, error) {
	headObj, err := codeClient.Commit(ctx, repoRef, res.fixHeadCommit)
	if err != nil {
		if errors.Is(err, code.ErrRevisionNotFound) {
			return nil, fmt.Errorf("%w: fix head commit %s not found on forge in %q: %w",
				ErrMismatch, res.fixHeadCommit, res.repo, err)
		}
		return nil, fmt.Errorf("createpr: read fix commit %s: %w", res.fixHeadCommit, err)
	}

	baseOID := code.OID(res.baseCommit)
	if !slices.Contains(headObj.Parents, baseOID) {
		mb, mbErr := codeClient.MergeBase(ctx, repoRef, res.baseCommit, res.fixHeadCommit)
		if mbErr != nil {
			if errors.Is(mbErr, code.ErrUnsupported) {
				return nil, fmt.Errorf("%w: verify commit ancestry on forge: %w", ErrUnsupported, mbErr)
			}
			return nil, fmt.Errorf("%w: fix commit %s is not descended from %s: %w",
				ErrMismatch, res.fixHeadCommit, res.baseCommit, mbErr)
		}
		if mb != baseOID {
			return nil, fmt.Errorf("%w: fix commit %s merge base %s does not match verified base %s",
				ErrMismatch, res.fixHeadCommit, mb, res.baseCommit)
		}
	}

	diff, err := codeClient.Compare(ctx, repoRef, res.baseCommit, res.fixHeadCommit, code.CompareOptions{
		Mode: code.Direct,
	})
	if err != nil {
		return nil, fmt.Errorf("createpr: compare base %s to fix %s: %w", res.baseCommit, res.fixHeadCommit, err)
	}
	if len(diff.Changes) == 0 {
		return nil, fmt.Errorf("%w: forge commit %s has no changes relative to %s",
			ErrEmptyFix, res.fixHeadCommit, res.baseCommit)
	}

	paths := diffPaths(diff.Changes)
	if err := checkChangedFilesMatch(fix.ChangedFiles, paths); err != nil {
		return nil, err
	}

	return paths, nil
}

func existingBranchMatches(
	ctx context.Context,
	codeClient CodeClient,
	repoRef code.RepositoryRef,
	res resolvedRequest,
	ext ExtractedFix,
	commitMsg string,
	author code.Signature,
	expectedPaths []string,
	existingOID code.OID,
) (bool, error) {
	if ext.PublishedOnForge {
		return existingOID == code.OID(res.fixHeadCommit), nil
	}

	existingCommit, err := codeClient.Commit(ctx, repoRef, string(existingOID))
	if err != nil {
		return false, err
	}
	if len(existingCommit.Parents) != 1 || existingCommit.Parents[0] != code.OID(res.baseCommit) {
		return false, nil
	}
	if strings.TrimRight(existingCommit.Message, "\n") != strings.TrimRight(commitMsg, "\n") {
		return false, nil
	}
	if existingCommit.Author.Name != author.Name || existingCommit.Author.Email != author.Email {
		return false, nil
	}

	diff, err := codeClient.Compare(ctx, repoRef, res.baseCommit, string(existingOID), code.CompareOptions{
		Mode: code.Direct,
	})
	if err != nil {
		return false, err
	}
	if len(diff.Changes) == 0 {
		return false, nil
	}

	return slices.Equal(diffPaths(diff.Changes), sortedUnique(expectedPaths)), nil
}

func openOrReuseProposal(
	ctx context.Context,
	changesClient ChangesClient,
	sourceID string,
	res resolvedRequest,
	publishedCommit code.OID,
	title, desc string,
	draft bool,
) (stage.ProposalRef, error) {
	existing, conflict, err := findOpenProposal(ctx, changesClient, sourceID, res, publishedCommit)
	if err != nil {
		return stage.ProposalRef{}, proposalPublishError(res, publishedCommit, nil, ErrProposalFailed, err)
	}
	if conflict != nil {
		return stage.ProposalRef{}, proposalPublishError(res, publishedCommit, conflict, ErrProposalConflict, nil)
	}
	if existing != nil {
		return proposalRefFromChange(sourceID, res, publishedCommit, *existing)
	}

	created, createErr := changesClient.Create(ctx, changes.RepositoryRef{
		Source:     sourceID,
		Repository: res.repo,
	}, changes.NewChange{
		Title:        title,
		Description:  desc,
		SourceBranch: res.sourceBranch,
		TargetBranch: res.targetBranch,
		Draft:        draft,
	})
	if createErr == nil {
		return proposalRefFromChange(sourceID, res, publishedCommit, created)
	}

	if ctx.Err() == nil && shouldRecoverProposalCreate(createErr) {
		recovered, recConflict, recErr := findOpenProposal(ctx, changesClient, sourceID, res, publishedCommit)
		if recErr == nil && recovered != nil {
			return proposalRefFromChange(sourceID, res, publishedCommit, *recovered)
		}
		if recErr == nil && recConflict != nil {
			return stage.ProposalRef{}, proposalPublishError(res, publishedCommit, recConflict, ErrProposalConflict, createErr)
		}
	}

	sentinel := ErrProposalFailed
	if isUncertainProposalError(createErr) {
		sentinel = ErrProposalUncertain
	}

	return stage.ProposalRef{}, proposalPublishError(res, publishedCommit, nil, sentinel, createErr)
}

func findOpenProposal(
	ctx context.Context,
	changesClient ChangesClient,
	sourceID string,
	res resolvedRequest,
	publishedCommit code.OID,
) (matched, conflicting *changes.ChangeRequest, err error) {
	items, err := changesClient.List(ctx, changes.ListOptions{
		Source:     sourceID,
		Repository: res.repo,
		State:      string(changes.Open),
	})
	if err != nil {
		return nil, nil, err
	}

	for i := range items {
		pr := items[i]
		if pr.SourceBranch != res.sourceBranch || pr.TargetBranch != res.targetBranch {
			continue
		}
		if pr.SourceRepository != "" && !strings.EqualFold(pr.SourceRepository, res.repo) {
			continue
		}
		if pr.Revision.Head != "" && !strings.EqualFold(pr.Revision.Head, string(publishedCommit)) {
			return nil, &pr, nil
		}
		return &pr, nil, nil
	}

	return nil, nil, nil
}

func shouldRecoverProposalCreate(err error) bool {
	var fe *forgehttp.Error
	if !errors.As(err, &fe) {
		return true
	}

	return fe.StatusCode >= http.StatusInternalServerError ||
		fe.StatusCode == http.StatusConflict ||
		fe.StatusCode == http.StatusUnprocessableEntity
}

func isUncertainProposalError(err error) bool {
	var fe *forgehttp.Error
	if !errors.As(err, &fe) {
		return true
	}

	return fe.StatusCode >= http.StatusInternalServerError
}

func proposalRefFromChange(
	sourceID string,
	res resolvedRequest,
	publishedCommit code.OID,
	pr changes.ChangeRequest,
) (stage.ProposalRef, error) {
	ref := stage.ProposalRef{
		Connection:   sourceID,
		Repository:   firstNonEmpty(pr.Ref.Repository, res.repo),
		Number:       pr.Ref.Number,
		Title:        pr.Title,
		SourceBranch: firstNonEmpty(pr.SourceBranch, res.sourceBranch),
		TargetBranch: firstNonEmpty(pr.TargetBranch, res.targetBranch),
		HeadCommit:   firstNonEmpty(pr.Revision.Head, string(publishedCommit)),
		Draft:        pr.Draft,
		State:        firstNonEmpty(string(pr.State), string(changes.Open)),
		WebURL:       pr.WebURL,
	}
	if err := ref.Validate(); err != nil {
		return stage.ProposalRef{}, proposalPublishError(res, publishedCommit, nil, ErrProposalFailed, err)
	}

	return ref, nil
}

func branchPublishError(
	res resolvedRequest,
	branchRef, headCommit, existingCommit string,
	created, uncertain bool,
	sentinel, cause error,
) error {
	return &PublishError{
		Stage:           "branch",
		Connection:      res.connection,
		Repository:      res.repo,
		SourceBranch:    res.sourceBranch,
		BranchRef:       branchRef,
		TargetBranch:    res.targetBranch,
		BaseCommit:      res.baseCommit,
		HeadCommit:      headCommit,
		ExistingCommit:  existingCommit,
		BranchCreated:   created,
		BranchUncertain: uncertain,
		Err:             sentinel,
		Cause:           cause,
	}
}

func proposalPublishError(
	res resolvedRequest,
	publishedCommit code.OID,
	conflict *changes.ChangeRequest,
	sentinel, cause error,
) error {
	pubErr := &PublishError{
		Stage:         "proposal",
		Connection:    res.connection,
		Repository:    res.repo,
		SourceBranch:  res.sourceBranch,
		BranchRef:     "refs/heads/" + res.sourceBranch,
		TargetBranch:  res.targetBranch,
		BaseCommit:    res.baseCommit,
		HeadCommit:    string(publishedCommit),
		BranchCreated: true,
		Err:           sentinel,
		Cause:         cause,
	}
	if conflict != nil {
		pubErr.ProposalNumber = conflict.Ref.Number
		pubErr.ProposalURL = conflict.WebURL
		pubErr.ExistingCommit = conflict.Revision.Head
	}

	return pubErr
}

func changePaths(list []code.FileChange) []string {
	out := make([]string, 0, len(list))
	for _, ch := range list {
		out = append(out, ch.Path)
	}

	return sortedUnique(out)
}

func diffPaths(list []code.Change) []string {
	out := make([]string, 0, len(list))
	for _, ch := range list {
		if ch.Path != "" {
			out = append(out, ch.Path)
		}
		if ch.OldPath != "" {
			out = append(out, ch.OldPath)
		}
	}

	return sortedUnique(out)
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
