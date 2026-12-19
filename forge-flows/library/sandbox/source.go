package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-connector/library/connector"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	bundleRefName        = "refs/forge-flows/target"
	stagingRemoveTimeout = 10 * time.Second
	gitWaitDelay         = 2 * time.Second
)

// CheckoutManager is the narrow forge-checkouts contract used by
// CheckoutsSource to fetch connected revisions into short-lived isolated
// staging copies and remove them immediately after bundling.
// *checkouts.Manager satisfies this interface directly.
type CheckoutManager interface {
	Create(ctx context.Context, in checkouts.Input) (checkouts.Checkout, error)
	Remove(ctx context.Context, id string, discard bool) error
}

var _ CheckoutManager = (*checkouts.Manager)(nil)

// ResolveFromConnector adapts a forge-connector Client to checkouts.Resolve.
// It queries available connections on every call so rotated or revoked
// connections apply immediately without storing forge credentials.
func ResolveFromConnector(client *connector.Client) checkouts.Resolve {
	return func(ctx context.Context, sourceID string) (*forgeauth.GitRemote, error) {
		if client == nil {
			return nil, fmt.Errorf("%w: connector client is nil", ErrInvalid)
		}
		if strings.TrimSpace(sourceID) == "" {
			return nil, fmt.Errorf("%w: connection id is required", ErrInvalid)
		}

		conns, err := client.Connections(ctx)
		if err != nil {
			return nil, fmt.Errorf("sandbox: load connector connections: %w", err)
		}
		for _, c := range conns {
			if string(c.ID) == sourceID {
				if c.Git == nil {
					return nil, fmt.Errorf("%w: connection %q has no git endpoint", ErrInvalid, sourceID)
				}
				return c.Git, nil
			}
		}

		return nil, fmt.Errorf("%w: connection %q is not available", checkouts.ErrNotFound, sourceID)
	}
}

// CheckoutsSource implements RevisionSource by fetching connected repositories
// through forge-checkouts (backed by forge-connector) into a temporary
// isolated staging copy, packaging the exact commit as a credential-free Git
// bundle and removing the staging copy immediately.
//
// No untrusted process runs on the host checkout; the bundle is unpacked inside
// the forge-environments sandbox.
type CheckoutsSource struct {
	manager CheckoutManager
}

var _ RevisionSource = (*CheckoutsSource)(nil)

// NewCheckoutsSource constructs a CheckoutsSource backed by manager.
func NewCheckoutsSource(manager CheckoutManager) (*CheckoutsSource, error) {
	if manager == nil {
		return nil, fmt.Errorf("%w: checkouts manager is required", ErrInvalid)
	}

	return &CheckoutsSource{manager: manager}, nil
}

// FetchBundle fetches req.Commit from the connected repository through
// forge-checkouts, verifies the exact commit SHA and returns a credential-free
// Git bundle bounded by req.MaxBytes.
func (s *CheckoutsSource) FetchBundle(ctx context.Context, req RevisionRequest) (RevisionBundle, error) {
	commit, maxBytes, err := validateRevisionRequest(req, true)
	if err != nil {
		return RevisionBundle{}, err
	}

	repo := checkouts.Repository{
		Source: strings.TrimSpace(req.Connection),
		Path:   strings.TrimSpace(req.Repository),
	}

	w, err := s.createStagingCheckout(ctx, repo, commit, strings.TrimSpace(req.Branch))
	if err != nil {
		return RevisionBundle{}, err
	}
	defer removeStagingCheckout(ctx, s.manager, w.ID)

	return bundleCommitFromRepo(ctx, w.Location, commit, maxBytes)
}

func (s *CheckoutsSource) createStagingCheckout(
	ctx context.Context,
	repo checkouts.Repository,
	commit string,
	branch string,
) (checkouts.Checkout, error) {
	w, err := s.manager.Create(ctx, checkouts.Input{
		Repository: repo,
		Reference:  commit,
		Mode:       checkouts.Isolated,
	})
	if err == nil {
		return w, nil
	}
	if !errors.Is(err, checkouts.ErrNotFound) || branch == "" {
		return checkouts.Checkout{}, fmt.Errorf("sandbox: fetch revision %s via forge-checkouts: %w", commit, err)
	}

	// Some Git servers advertise branch refs but forbid raw commit SHA wants.
	// Fetch the verified branch ref, then bundleCommitFromRepo verifies that
	// the exact triggered commit exists in that history.
	w, fallbackErr := s.manager.Create(ctx, checkouts.Input{
		Repository: repo,
		Reference:  "refs/heads/" + branch,
		Mode:       checkouts.Isolated,
	})
	if fallbackErr != nil {
		return checkouts.Checkout{}, fmt.Errorf("sandbox: fetch revision %s (branch %q) via forge-checkouts: %w",
			commit, branch, fallbackErr)
	}

	return w, nil
}

func removeStagingCheckout(ctx context.Context, manager CheckoutManager, id string) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stagingRemoveTimeout)
	defer cancel()

	_ = manager.Remove(cleanCtx, id, true)
}

// LocalSource implements RevisionSource against a caller-supplied map of
// read-only local Git repositories (keyed by owner/name repository path).
// LocalSource never writes to the caller's repositories and is intended for
// local development and deterministic tests.
type LocalSource struct {
	repos map[string]string
}

var _ RevisionSource = (*LocalSource)(nil)

// NewLocalSource constructs a LocalSource mapping repository paths (for example
// "acme/app") to local Git repository directories.
func NewLocalSource(repos map[string]string) (*LocalSource, error) {
	if len(repos) == 0 {
		return nil, fmt.Errorf("%w: at least one local repository mapping is required", ErrInvalid)
	}

	cleaned := make(map[string]string, len(repos))
	for repo, dir := range repos {
		repo = strings.TrimSpace(repo)
		if !isSafeRepoPath(repo) {
			return nil, fmt.Errorf("%w: invalid repository key %q", ErrInvalid, repo)
		}
		if strings.TrimSpace(dir) == "" {
			return nil, fmt.Errorf("%w: empty local path for repository %q", ErrInvalid, repo)
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve path for %q: %w", ErrInvalid, repo, err)
		}
		cleaned[repo] = abs
	}

	return &LocalSource{repos: cleaned}, nil
}

// FetchBundle packages req.Commit from the mapped local Git repository without
// modifying that repository or its refs.
func (s *LocalSource) FetchBundle(ctx context.Context, req RevisionRequest) (RevisionBundle, error) {
	commit, maxBytes, err := validateRevisionRequest(req, false)
	if err != nil {
		return RevisionBundle{}, err
	}

	repo := strings.TrimSpace(req.Repository)
	dir, ok := s.repos[repo]
	if !ok {
		return RevisionBundle{}, fmt.Errorf("%w: repository %q is not configured in local source", ErrInvalid, repo)
	}

	return bundleCommitFromRepo(ctx, dir, commit, maxBytes)
}

func validateRevisionRequest(req RevisionRequest, requireConnection bool) (commit string, maxBytes int, err error) {
	if requireConnection && strings.TrimSpace(req.Connection) == "" {
		return "", 0, fmt.Errorf("%w: trigger connection is required for connected checkout", ErrInvalid)
	}
	if !isSafeRepoPath(strings.TrimSpace(req.Repository)) {
		return "", 0, fmt.Errorf("%w: invalid repository %q", ErrInvalid, req.Repository)
	}

	commit, ok := normalizeCommitSHA(strings.TrimSpace(req.Commit))
	if !ok {
		return "", 0, fmt.Errorf("%w: commit %q must be a full commit SHA", ErrInvalid, req.Commit)
	}

	maxBytes = req.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxBundleBytes
	}
	if maxBytes < 0 || maxBytes > DefaultMaxBundleBytes {
		return "", 0, fmt.Errorf("%w: invalid max bundle size %d", ErrInvalid, req.MaxBytes)
	}

	return commit, maxBytes, nil
}

// bundleCommitFromRepo creates a credential-free Git bundle containing the
// exact commit from srcRepo without writing to srcRepo.
func bundleCommitFromRepo(ctx context.Context, srcRepo, commit string, maxBytes int) (RevisionBundle, error) {
	tmpRoot, err := os.MkdirTemp("", "forge-flows-bundle-*")
	if err != nil {
		return RevisionBundle{}, fmt.Errorf("sandbox: create staging temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	bareDir := filepath.Join(tmpRoot, "repo.git")
	if _, err := runHostGit(ctx, tmpRoot,
		"-c", "protocol.allow=never",
		"-c", "protocol.file.allow=always",
		"clone", "--bare", "--shared", "--quiet", "--", srcRepo, bareDir,
	); err != nil {
		return RevisionBundle{}, fmt.Errorf("%w: clone staging copy: %w", ErrProvisionFailed, err)
	}

	resolved, err := runHostGit(ctx, bareDir, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
	if err != nil {
		return RevisionBundle{}, fmt.Errorf("%w: commit %s not found in repository: %w", ErrRevisionMismatch, commit, err)
	}
	normResolved, ok := normalizeCommitSHA(strings.TrimSpace(resolved))
	if !ok || normResolved != commit {
		return RevisionBundle{}, fmt.Errorf("%w: resolved commit %q does not match %q", ErrRevisionMismatch, strings.TrimSpace(resolved), commit)
	}

	if _, err := runHostGit(ctx, bareDir, "update-ref", bundleRefName, normResolved); err != nil {
		return RevisionBundle{}, fmt.Errorf("%w: pin bundle ref: %w", ErrProvisionFailed, err)
	}

	bundlePath := filepath.Join(tmpRoot, "revision.bundle")
	if _, err := runHostGit(ctx, bareDir, "bundle", "create", "--quiet", bundlePath, bundleRefName); err != nil {
		return RevisionBundle{}, fmt.Errorf("%w: create git bundle: %w", ErrProvisionFailed, err)
	}

	data, err := readBoundedFile(bundlePath, maxBytes)
	if err != nil {
		return RevisionBundle{}, err
	}

	return RevisionBundle{
		Commit: normResolved,
		Ref:    bundleRefName,
		Bundle: data,
	}, nil
}

func readBoundedFile(filePath string, maxBytes int) ([]byte, error) {
	f, err := os.Open(filePath) //nolint:gosec // filePath is created inside our private MkdirTemp directory.
	if err != nil {
		return nil, fmt.Errorf("%w: open git bundle: %w", ErrProvisionFailed, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat git bundle: %w", ErrProvisionFailed, err)
	}
	if info.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("%w: bundle size %d exceeds limit %d", ErrBundleTooLarge, info.Size(), maxBytes)
	}

	limited := io.LimitReader(f, int64(maxBytes)+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("%w: read git bundle: %w", ErrProvisionFailed, err)
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("%w: bundle size exceeds limit %d", ErrBundleTooLarge, maxBytes)
	}

	return data, nil
}

func runHostGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "maintenance.auto=false",
		"-c", "gc.auto=0",
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...) //nolint:gosec // fixed git binary with validated arguments.
	cmd.WaitDelay = gitWaitDelay
	cmd.Dir = dir
	cmd.Env = cleanHostGitEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, snippet([]byte(msg)))
	}

	return stdout.String(), nil
}

func cleanHostGitEnv() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			env = append(env, entry)
		}
	}

	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
	)
}
