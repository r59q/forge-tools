package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	headMarker = "FORGE_FLOWS_HEAD="
	dirMarker  = "FORGE_FLOWS_DIR="

	maxStderrSnippetBytes = 512
)

const checkoutScript = `set -eu
target=$1
bundle_rel=$2
ref=$3
commit=$4
bundle_dir=$(cd "$(dirname "$bundle_rel")" && pwd -P)
bundle="$bundle_dir/$(basename "$bundle_rel")"
trap 'rm -rf "$bundle_dir"' EXIT
rm -rf "$target"
mkdir -p "$target"
git init -q "$target"
git -C "$target" -c protocol.allow=never -c protocol.file.allow=always fetch -q --no-tags "$bundle" "$ref"
git -C "$target" checkout -q --detach "$commit"
head=$(git -C "$target" rev-parse --verify HEAD)
dir=$(cd "$target" && pwd -P)
printf 'FORGE_FLOWS_HEAD=%s\nFORGE_FLOWS_DIR=%s\n' "$head" "$dir"`

const probeWorkspaceScript = `set -eu
target=$1
mkdir -p "$target"
dir=$(cd "$target" && pwd -P)
test -w "$dir"
printf 'FORGE_FLOWS_DIR=%s\n' "$dir"`

func (p *Provisioner) prepareWorkspace(
	ctx context.Context,
	resourceID string,
	targetDir string,
	v validatedRequest,
) (workDir, verifiedCommit string, err error) {
	if !v.checkout {
		dir, err := p.probeWorkspace(ctx, resourceID, targetDir)
		return dir, v.commit, err
	}

	bundle, err := p.revisions.FetchBundle(ctx, RevisionRequest{
		Connection: v.connection,
		Repository: v.repository,
		Branch:     v.branch,
		Commit:     v.commit,
		MaxBytes:   p.maxBundleBytes,
	})
	if err != nil {
		return "", "", fmt.Errorf("sandbox: prepare revision %s: %w", v.commit, err)
	}
	if err := validateRevisionBundle(bundle, v.commit, p.maxBundleBytes); err != nil {
		return "", "", err
	}

	stagePath := path.Join(".forge-flows-stage", randomHex(8), "repo.bundle")
	res, err := p.broker.RunWorkload(ctx, resourceID, environments.WorkloadInput{
		Command: []string{"sh", "-c", checkoutScript, "forge-flows-checkout", targetDir, stagePath, bundle.Ref, v.commit},
		Files: map[string][]byte{
			stagePath: bundle.Bundle,
		},
	})
	if err != nil {
		return "", "", fmt.Errorf("%w: checkout workload failed: %w", ErrProvisionFailed, err)
	}
	if res.ExitCode != 0 {
		return "", "", fmt.Errorf("%w: checkout exited with status %d: %s", ErrProvisionFailed, res.ExitCode, snippet(res.Stderr))
	}

	gotHead, gotDir := parseMarkers(string(res.Stdout))
	normHead, ok := normalizeCommitSHA(gotHead)
	if !ok || normHead != v.commit {
		return "", "", fmt.Errorf("%w: sandbox checked out %q, want %q", ErrRevisionMismatch, gotHead, v.commit)
	}
	if gotDir == "" {
		return "", "", fmt.Errorf("%w: checkout did not report workspace directory", ErrProvisionFailed)
	}

	return gotDir, normHead, nil
}

func (p *Provisioner) probeWorkspace(ctx context.Context, resourceID, targetDir string) (string, error) {
	res, err := p.broker.RunWorkload(ctx, resourceID, environments.WorkloadInput{
		Command: []string{"sh", "-c", probeWorkspaceScript, "forge-flows-probe", targetDir},
	})
	if err != nil {
		return "", fmt.Errorf("%w: workspace readiness probe failed: %w", ErrNotReady, err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("%w: workspace readiness probe exited with status %d: %s", ErrNotReady, res.ExitCode, snippet(res.Stderr))
	}

	_, gotDir := parseMarkers(string(res.Stdout))
	if gotDir == "" {
		return "", fmt.Errorf("%w: workspace readiness probe did not report directory", ErrNotReady)
	}

	return gotDir, nil
}

func validateRevisionBundle(bundle RevisionBundle, wantCommit string, maxBytes int) error {
	gotCommit, ok := normalizeCommitSHA(strings.TrimSpace(bundle.Commit))
	if !ok || gotCommit != wantCommit {
		return fmt.Errorf("%w: revision source returned commit %q, want %q", ErrRevisionMismatch, bundle.Commit, wantCommit)
	}
	if strings.TrimSpace(bundle.Ref) == "" || strings.HasPrefix(bundle.Ref, "-") || strings.ContainsAny(bundle.Ref, " \t\r\n\x00") {
		return fmt.Errorf("%w: revision bundle has invalid ref %q", ErrProvisionFailed, bundle.Ref)
	}
	if len(bundle.Bundle) == 0 {
		return fmt.Errorf("%w: revision bundle is empty", ErrProvisionFailed)
	}
	if len(bundle.Bundle) > maxBytes {
		return fmt.Errorf("%w: bundle size %d exceeds limit %d", ErrBundleTooLarge, len(bundle.Bundle), maxBytes)
	}

	return nil
}

func parseMarkers(stdout string) (head, dir string) {
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		if val, ok := strings.CutPrefix(line, headMarker); ok {
			head = strings.TrimSpace(val)
		}
		if val, ok := strings.CutPrefix(line, dirMarker); ok {
			dir = strings.TrimSpace(val)
		}
	}

	return head, dir
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > maxStderrSnippetBytes {
		return s[:maxStderrSnippetBytes] + "..."
	}

	return s
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}

	return hex.EncodeToString(b)
}
