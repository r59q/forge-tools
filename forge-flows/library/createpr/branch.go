package createpr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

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
