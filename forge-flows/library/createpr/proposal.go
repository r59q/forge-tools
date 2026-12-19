package createpr

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/r59q/forge-tools/forge-changes/library/changes"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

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
