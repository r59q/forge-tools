// Package createpr implements stage.CreatePRStage for forge-flows by
// coordinating a verified workspace fix into a distinct source branch via
// forge-code and opening a pull request against the configured target branch
// via forge-changes, using connector-supplied forge access.
//
// Host Git is never executed inside untrusted sandbox copies, target branches
// are never overwritten, and no merge is requested.
package createpr

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/agent"
	"github.com/r59q/forge-tools/forge-changes/library/changes"
	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const (
	// DefaultBranchPrefix prefixes generated head branch names when neither
	// CreatePRConfig.BranchPrefix nor a usable distinct FixResult.Branch is set.
	DefaultBranchPrefix = "forge-flows/fix/"
	// DefaultAuthorName is the default Git commit author name used when
	// Options.Author is zero and the extractor supplies no author.
	DefaultAuthorName = "forge-flows"
	// DefaultAuthorEmail is the default Git commit author email used when
	// Options.Author is zero and the extractor supplies no author.
	DefaultAuthorEmail = "forge-flows@local"
	// DefaultMaxDescriptionBytes caps the rendered pull request body size.
	DefaultMaxDescriptionBytes = 48 << 10
	// DefaultMaxWriteBytes caps total extracted file content for one fix commit,
	// matching forge-code's default 64 MiB write limit.
	DefaultMaxWriteBytes int64 = 64 << 20
	// MaxWorkloadBlobBytes caps a single file blob read out of a remote
	// forge-environments sandbox via WorkloadResult.Stdout (1 MiB limit after
	// base64 encoding and framing overhead).
	MaxWorkloadBlobBytes = 700 << 10
)

var (
	// ErrInvalid reports malformed options, stage requests, branch names or
	// extractor results.
	ErrInvalid = errors.New("createpr: invalid argument")
	// ErrFixNotReady reports an absent, unfinished, failed, timed-out or
	// cancelled upstream prompt tree or fix.
	ErrFixNotReady = errors.New("createpr: fix is not ready")
	// ErrEmptyFix reports a fix that produces no repository changes relative
	// to the verified base revision.
	ErrEmptyFix = errors.New("createpr: empty fix")
	// ErrMismatch reports a repository, base commit, target branch, sandbox or
	// changed-file mismatch between trigger context, fix metadata and forge state.
	ErrMismatch = errors.New("createpr: repository or revision mismatch")
	// ErrBranchRejected reports that the forge refused the branch push (for
	// example branch protection, hooks, token scope or signed-commit rules).
	ErrBranchRejected = errors.New("createpr: forge rejected branch update")
	// ErrBranchConflict reports that the target source branch already exists
	// on the forge with unrelated commits and will not be overwritten.
	ErrBranchConflict = errors.New("createpr: source branch already exists with different content")
	// ErrBranchUncertain reports that the branch push failed in transit and
	// forge-code could not confirm whether the ref moved.
	ErrBranchUncertain = errors.New("createpr: branch update outcome uncertain")
	// ErrProposalFailed reports that pull request creation failed after the
	// source branch was verified on the forge.
	ErrProposalFailed = errors.New("createpr: pull request creation failed")
	// ErrProposalConflict reports that an open pull request already exists for
	// the same source and target branches pointing to a different commit.
	ErrProposalConflict = errors.New("createpr: conflicting open pull request already exists")
	// ErrProposalUncertain reports that pull request creation failed with an
	// uncertain outcome and recovery lookup could not confirm the proposal.
	ErrProposalUncertain = errors.New("createpr: pull request creation outcome uncertain")
	// ErrUnsupported reports a missing forge or source capability (such as a
	// source without a Git remote or a SHA-256 repository).
	ErrUnsupported = errors.New("createpr: unsupported operation")
	// ErrTooLarge reports that extracted workspace changes exceed size limits.
	ErrTooLarge = errors.New("createpr: fix exceeds size limit")
)

// PublishError records a branch or proposal failure while preserving enough
// repository, branch and commit identity for operators to inspect any branch
// that was already created or left in an uncertain state on the forge.
type PublishError struct {
	// Stage identifies the phase that failed ("branch" or "proposal").
	Stage string
	// Connection is the logical forge-connector connection ID.
	Connection string
	// Repository is the triggering owner/name repository path.
	Repository string
	// SourceBranch is the distinct head branch name targeted for publication.
	SourceBranch string
	// BranchRef is the full Git ref name ("refs/heads/" + SourceBranch).
	BranchRef string
	// TargetBranch is the pull request destination branch.
	TargetBranch string
	// BaseCommit is the verified base commit SHA.
	BaseCommit string
	// HeadCommit is the published forge commit SHA, when known.
	HeadCommit string
	// ExistingCommit is the commit SHA already observed at BranchRef on conflict.
	ExistingCommit string
	// BranchCreated reports that BranchRef is confirmed present on the forge.
	BranchCreated bool
	// BranchUncertain reports that a branch push may have landed on the forge.
	BranchUncertain bool
	// ProposalNumber identifies a conflicting existing proposal, when known.
	ProposalNumber int64
	// ProposalURL links to a conflicting existing proposal, when known.
	ProposalURL string
	// Err is the package sentinel error classifying the failure.
	Err error
	// Cause is the underlying forge or transport error, if any.
	Cause error
}

// Error formats the failure along with repository, branch and commit identity.
func (e *PublishError) Error() string {
	var parts []string
	if e.Err != nil {
		parts = append(parts, e.Err.Error())
	} else {
		parts = append(parts, "createpr: publish failed")
	}

	var meta []string
	if e.Repository != "" {
		meta = append(meta, "repo="+e.Repository)
	}
	if e.SourceBranch != "" {
		meta = append(meta, "branch="+e.SourceBranch)
	}
	if e.TargetBranch != "" {
		meta = append(meta, "target="+e.TargetBranch)
	}
	if e.HeadCommit != "" {
		meta = append(meta, "head="+e.HeadCommit)
	}
	if e.ExistingCommit != "" {
		meta = append(meta, "existing="+e.ExistingCommit)
	}
	if e.BranchCreated {
		meta = append(meta, "branch_created=true")
	}
	if e.BranchUncertain {
		meta = append(meta, "branch_uncertain=true")
	}
	if e.ProposalNumber > 0 {
		meta = append(meta, fmt.Sprintf("proposal=#%d", e.ProposalNumber))
	}
	if len(meta) > 0 {
		parts = append(parts, "("+strings.Join(meta, " ")+")")
	}
	if e.Cause != nil {
		parts = append(parts, e.Cause.Error())
	}

	return strings.Join(parts, ": ")
}

// Unwrap exposes both the package sentinel error and underlying cause for
// errors.Is and errors.As matching.
func (e *PublishError) Unwrap() []error {
	var out []error
	if e.Err != nil {
		out = append(out, e.Err)
	}
	if e.Cause != nil {
		out = append(out, e.Cause)
	}

	return out
}

// Source pairs a logical forge-connector connection ID with an authenticated
// REST session and Git HTTP remote. Callers obtain sources from forge-connector
// so createpr never handles forge credentials directly.
type Source struct {
	// ID is the logical forge-connector connection ID.
	ID string
	// Session supplies authenticated forge REST API access.
	Session *forgeauth.Session
	// Git supplies authenticated Git smart-HTTP access for forge-code writes.
	Git *forgeauth.GitRemote
}

// SourceProvider returns the connector-backed forge sources available for a
// create_pr invocation. Querying on demand lets rotated or revoked connections
// take effect immediately.
type SourceProvider func(ctx context.Context) ([]Source, error)

// FromConnector returns a SourceProvider backed by a forge-connector client.
func FromConnector(client *connector.Client) SourceProvider {
	return func(ctx context.Context) ([]Source, error) {
		if client == nil {
			return nil, fmt.Errorf("%w: connector client is nil", ErrInvalid)
		}

		conns, err := client.Connections(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]Source, len(conns))
		for i, c := range conns {
			out[i] = Source{ID: string(c.ID), Session: c.Session, Git: c.Git}
		}

		return out, nil
	}
}

// StaticSources returns a SourceProvider backed by a fixed set of sources.
func StaticSources(sources ...Source) SourceProvider {
	cloned := slices.Clone(sources)
	return func(context.Context) ([]Source, error) {
		return slices.Clone(cloned), nil
	}
}

// CodeClient is the narrow forge-code contract used to verify revisions and
// publish fix commits or refs. *code.Client satisfies this interface directly.
type CodeClient interface {
	Capabilities(source string) (code.Capabilities, error)
	Resolve(ctx context.Context, r code.RepositoryRef, rev string) (code.Resolved, error)
	Commit(ctx context.Context, r code.RepositoryRef, rev string) (code.Commit, error)
	MergeBase(ctx context.Context, r code.RepositoryRef, a, b string) (code.OID, error)
	Compare(ctx context.Context, r code.RepositoryRef, base, head string, opts code.CompareOptions) (code.Diff, error)
	CreateCommit(ctx context.Context, r code.RepositoryRef, n code.NewCommit) (code.Commit, error)
	UpdateRefs(ctx context.Context, r code.RepositoryRef, u ...code.RefUpdate) error
}

var _ CodeClient = (*code.Client)(nil)

// ChangesClient is the narrow forge-changes contract used to check for open
// proposals and open a pull request. Merge is intentionally omitted.
// *changes.Client satisfies this interface directly.
type ChangesClient interface {
	List(ctx context.Context, o changes.ListOptions) ([]changes.ChangeRequest, error)
	Create(ctx context.Context, r changes.RepositoryRef, n changes.NewChange) (changes.ChangeRequest, error)
}

var _ ChangesClient = (*changes.Client)(nil)

// WorkloadBroker is the narrow forge-environments contract used by
// WorkloadExtractor to extract fix changes inside an isolated sandbox without
// running host Git on untrusted copies. *environments.Broker satisfies it.
type WorkloadBroker interface {
	RunWorkload(ctx context.Context, id string, in environments.WorkloadInput) (environments.WorkloadResult, error)
}

var _ WorkloadBroker = (*environments.Broker)(nil)

// AgentTreeReader is the narrow forge-agents read contract used by
// AgentTreeVerifier to verify an agent tree settled cleanly before publishing.
// *agent.Manager satisfies this interface directly.
type AgentTreeReader interface {
	Get(ctx context.Context, id string) (agent.Agent, error)
	List(ctx context.Context, f agent.Filter) ([]agent.Agent, error)
}

var _ AgentTreeReader = (*agent.Manager)(nil)

// TreeVerifier optionally verifies that the upstream agent tree identified by
// req.Fix completed successfully before any forge writes occur.
type TreeVerifier interface {
	VerifyTree(ctx context.Context, req stage.CreatePRRequest) error
}

// TreeVerifierFunc adapts a function to TreeVerifier.
type TreeVerifierFunc func(ctx context.Context, req stage.CreatePRRequest) error

// VerifyTree invokes f.
func (f TreeVerifierFunc) VerifyTree(ctx context.Context, req stage.CreatePRRequest) error {
	return f(ctx, req)
}

// ExtractRequest identifies the completed sandbox fix whose changes must be
// extracted for publication onto the forge.
type ExtractRequest struct {
	// Run identifies the flow execution.
	Run stage.Run
	// NodeID is the create_pr node ID.
	NodeID string
	// Repository is the triggering owner/name repository path.
	Repository string
	// BaseCommit is the verified full base commit SHA.
	BaseCommit string
	// HeadCommit is the full commit SHA reported in FixResult.HeadCommit.
	HeadCommit string
	// FixBranch is the workspace branch reported in FixResult.Branch.
	FixBranch string
	// SandboxID is the forge-environments sandbox ID reported in FixResult.
	SandboxID string
	// WorkDir is the workspace path extracted from FixResult workspace evidence, if present.
	WorkDir string
	// Fix carries the full FixResult contract value.
	Fix stage.FixResult
	// MaxBytes caps total extracted file content bytes.
	MaxBytes int64
}

// ExtractedFix carries the verified changes extracted from a sandbox workspace
// (or indicates that HeadCommit already exists on the forge for ref-only publication).
type ExtractedFix struct {
	// Repository optionally reports the repository observed by the extractor;
	// when set, it must match Trigger.Repository.
	Repository string
	// BaseCommit optionally reports the verified base commit SHA; when set, it
	// must match the verified base revision.
	BaseCommit string
	// HeadCommit optionally reports the verified workspace commit SHA; when
	// set, it must match FixResult.HeadCommit.
	HeadCommit string
	// Changes are the file additions, modifications, mode/symlink updates and
	// deletions relative to BaseCommit to publish via forge-code CreateCommit.
	Changes []code.FileChange
	// PublishedOnForge reports that HeadCommit was already transferred to the
	// forge via another trusted path, so forge-code UpdateRefs should publish
	// the source branch ref after verifying ancestry and a non-empty diff.
	PublishedOnForge bool
	// CommitMessage optionally supplies the commit message from the workspace.
	CommitMessage string
	// Author optionally supplies the commit author from the workspace.
	Author code.Signature
}

// ChangeExtractor extracts verified repository changes from a completed fix
// without running host Git inside an untrusted copy.
type ChangeExtractor interface {
	Extract(ctx context.Context, req ExtractRequest) (ExtractedFix, error)
}

// ExtractorFunc adapts a function to ChangeExtractor.
type ExtractorFunc func(ctx context.Context, req ExtractRequest) (ExtractedFix, error)

// Extract invokes f.
func (f ExtractorFunc) Extract(ctx context.Context, req ExtractRequest) (ExtractedFix, error) {
	return f(ctx, req)
}

// Options configures a createpr Stage. Zero values use safe package defaults.
type Options struct {
	// Sources supplies connector-backed forge sessions and Git remotes. Required.
	Sources SourceProvider
	// Extractor reads verified changes from a completed fix workspace. Required.
	Extractor ChangeExtractor
	// TreeVerifier optionally verifies that the upstream agent tree finished
	// successfully before publishing any branch or PR.
	TreeVerifier TreeVerifier
	// Author sets the fallback commit author for forge-code CreateCommit when
	// the extractor supplies no author. Defaults to DefaultAuthorName / DefaultAuthorEmail.
	Author code.Signature
	// Committer sets the commit committer for forge-code CreateCommit. Zero uses Author.
	Committer code.Signature
	// DefaultBranchPrefix optionally prefixes generated head branch names when
	// CreatePRConfig.BranchPrefix is empty. When both are empty, FixResult.Branch
	// is used directly (and must still differ from the target branch).
	DefaultBranchPrefix string
	// MaxWriteBytes caps total file content bytes in one published commit.
	// Zero uses DefaultMaxWriteBytes.
	MaxWriteBytes int64
	// MaxDescriptionBytes caps the rendered PR description size.
	// Zero uses DefaultMaxDescriptionBytes.
	MaxDescriptionBytes int
	// Now returns the current UTC time for fallback commit timestamps in tests.
	Now func() time.Time
}
