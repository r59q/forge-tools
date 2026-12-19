package createpr

import (
	"context"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	workloadBatchRawBytes = 512 << 10
	maxWorkloadErrSnippet = 512

	markerAuthorName  = "AUTHOR_NAME "
	markerAuthorEmail = "AUTHOR_EMAIL "
	markerAuthorTime  = "AUTHOR_TIME "
	markerMessageB64  = "MESSAGE_B64 "
	markerEntry       = "ENTRY "
	markerBlob        = "BLOB "
)

const extractMetadataScript = `set -eu
workdir=$1
base_commit=$2
head_commit=$3
fix_branch=$4

export GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_TERMINAL_PROMPT=0
export GIT_OPTIONAL_LOCKS=0

git_safe() {
	git -C "$workdir" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c maintenance.auto=false -c gc.auto=0 -c core.quotePath=false "$@"
}

git_safe rev-parse --is-inside-work-tree >/dev/null
resolved_base=$(git_safe rev-parse --verify --end-of-options "${base_commit}^{commit}")
resolved_head=$(git_safe rev-parse --verify --end-of-options "${head_commit}^{commit}")
if [ "$resolved_base" != "$base_commit" ] || [ "$resolved_head" != "$head_commit" ]; then
	echo "commit resolution mismatch" >&2
	exit 41
fi
if [ "$resolved_base" = "$resolved_head" ]; then
	echo "no changes relative to base commit" >&2
	exit 42
fi
git_safe merge-base --is-ancestor "$base_commit" "$head_commit"

if [ -n "$fix_branch" ] && git_safe show-ref --verify --quiet "refs/heads/$fix_branch"; then
	branch_head=$(git_safe rev-parse --verify "refs/heads/$fix_branch")
	if [ "$branch_head" != "$head_commit" ]; then
		echo "fix branch head does not match reported head commit" >&2
		exit 43
	fi
fi

printf 'AUTHOR_NAME %s\n' "$(git_safe show -s --format=%an "$head_commit" | base64 | tr -d '\r\n')"
printf 'AUTHOR_EMAIL %s\n' "$(git_safe show -s --format=%ae "$head_commit" | base64 | tr -d '\r\n')"
printf 'AUTHOR_TIME %s\n' "$(git_safe show -s --format=%at "$head_commit")"
printf 'MESSAGE_B64 %s\n' "$(git_safe show -s --format=%B "$head_commit" | base64 | tr -d '\r\n')"

git_safe diff-tree -r --no-renames --no-abbrev --raw "$base_commit" "$head_commit" | while IFS= read -r line; do
	[ -z "$line" ] && continue
	meta=${line%%	*}
	fpath=${line#*	}
	set -- $meta
	newmode=$2
	newoid=$4
	status=$5
	size=0
	if [ "$status" != "D" ] && [ "$newmode" != "160000" ]; then
		size=$(git_safe cat-file -s "$newoid")
	fi
	path_b64=$(printf '%s' "$fpath" | base64 | tr -d '\r\n')
	printf 'ENTRY %s %s %s %s %s\n' "$status" "$newmode" "$newoid" "$size" "$path_b64"
done`

const extractBlobsScript = `set -eu
workdir=$1
shift

export GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_TERMINAL_PROMPT=0
export GIT_OPTIONAL_LOCKS=0

git_safe() {
	git -C "$workdir" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c maintenance.auto=false -c gc.auto=0 "$@"
}

for oid in "$@"; do
	printf 'BLOB %s ' "$oid"
	git_safe cat-file blob "$oid" | base64 | tr -d '\r\n'
	printf '\n'
done`

// WorkloadExtractor extracts verified repository changes by running read-only
// Git commands inside an isolated forge-environments sandbox via
// WorkloadBroker.RunWorkload. Host Git is never invoked against the workspace.
type WorkloadExtractor struct {
	broker       WorkloadBroker
	workDir      func(ExtractRequest) (string, error)
	maxBlobBytes int
}

var _ ChangeExtractor = (*WorkloadExtractor)(nil)

// WorkloadExtractorOptions configures optional behavior on WorkloadExtractor.
type WorkloadExtractorOptions struct {
	// WorkDir optionally resolves the workspace directory inside the sandbox
	// when ExtractRequest.WorkDir is empty.
	WorkDir func(ExtractRequest) (string, error)
	// MaxBlobBytes caps any single blob read over WorkloadResult.Stdout.
	// Zero uses MaxWorkloadBlobBytes; values above MaxWorkloadBlobBytes fail NewWorkloadExtractor.
	MaxBlobBytes int
}

// NewWorkloadExtractor constructs a WorkloadExtractor backed by broker.
func NewWorkloadExtractor(broker WorkloadBroker, opts WorkloadExtractorOptions) (*WorkloadExtractor, error) {
	if broker == nil {
		return nil, fmt.Errorf("%w: workload broker is required", ErrInvalid)
	}
	maxBlob := opts.MaxBlobBytes
	if maxBlob == 0 {
		maxBlob = MaxWorkloadBlobBytes
	}
	if maxBlob < 0 || maxBlob > MaxWorkloadBlobBytes {
		return nil, fmt.Errorf("%w: max workload blob bytes must be between 0 and %d", ErrInvalid, MaxWorkloadBlobBytes)
	}

	return &WorkloadExtractor{
		broker:       broker,
		workDir:      opts.WorkDir,
		maxBlobBytes: maxBlob,
	}, nil
}

type diffTreeEntry struct {
	status  string
	newMode code.FileMode
	newOID  string
	size    int64
	path    string
}

type parsedMetadata struct {
	author  code.Signature
	message string
	entries []diffTreeEntry
}

// Extract reads the verified diff between req.BaseCommit and req.HeadCommit
// inside req.SandboxID and returns []code.FileChange ready for forge-code.
func (w *WorkloadExtractor) Extract(ctx context.Context, req ExtractRequest) (ExtractedFix, error) {
	workDir, err := w.resolveWorkDir(req)
	if err != nil {
		return ExtractedFix{}, err
	}

	metaRes, err := w.broker.RunWorkload(ctx, req.SandboxID, environments.WorkloadInput{
		Command: []string{
			"sh", "-c", extractMetadataScript, "forge-flows-extract",
			workDir, req.BaseCommit, req.HeadCommit, req.FixBranch,
		},
	})
	if err != nil {
		return ExtractedFix{}, fmt.Errorf("createpr: extract sandbox diff: %w", err)
	}
	if metaRes.StdoutTruncated {
		return ExtractedFix{}, fmt.Errorf("%w: sandbox diff metadata exceeded workload output limit", ErrTooLarge)
	}
	if metaRes.ExitCode != 0 {
		return ExtractedFix{}, classifyExtractExit(metaRes.ExitCode, metaRes.Stderr)
	}

	meta, err := parseMetadataOutput(string(metaRes.Stdout))
	if err != nil {
		return ExtractedFix{}, err
	}
	if len(meta.entries) == 0 {
		return ExtractedFix{}, fmt.Errorf("%w: sandbox diff between %s and %s is empty", ErrEmptyFix, req.BaseCommit, req.HeadCommit)
	}

	blobs, err := w.fetchBlobs(ctx, req.SandboxID, workDir, meta.entries, req.MaxBytes)
	if err != nil {
		return ExtractedFix{}, err
	}

	changesList, err := buildFileChanges(meta.entries, blobs)
	if err != nil {
		return ExtractedFix{}, err
	}

	return ExtractedFix{
		BaseCommit:    req.BaseCommit,
		HeadCommit:    req.HeadCommit,
		Changes:       changesList,
		CommitMessage: meta.message,
		Author:        meta.author,
	}, nil
}

func (w *WorkloadExtractor) resolveWorkDir(req ExtractRequest) (string, error) {
	dir := strings.TrimSpace(req.WorkDir)
	if dir == "" && w.workDir != nil {
		resolved, err := w.workDir(req)
		if err != nil {
			return "", err
		}
		dir = strings.TrimSpace(resolved)
	}
	if dir == "" {
		return "", fmt.Errorf("%w: sandbox work_dir is required to extract workspace changes", ErrInvalid)
	}

	return dir, nil
}

func (w *WorkloadExtractor) fetchBlobs(
	ctx context.Context,
	sandboxID, workDir string,
	entries []diffTreeEntry,
	maxTotalBytes int64,
) (map[string][]byte, error) {
	batches, err := planBlobBatches(entries, int64(w.maxBlobBytes), maxTotalBytes)
	if err != nil {
		return nil, err
	}

	blobs := make(map[string][]byte)
	for _, batch := range batches {
		args := append([]string{"sh", "-c", extractBlobsScript, "forge-flows-blobs", workDir}, batch...)
		res, err := w.broker.RunWorkload(ctx, sandboxID, environments.WorkloadInput{Command: args})
		if err != nil {
			return nil, fmt.Errorf("createpr: read sandbox blobs: %w", err)
		}
		if res.StdoutTruncated {
			return nil, fmt.Errorf("%w: sandbox blob output exceeded workload output limit", ErrTooLarge)
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("createpr: read sandbox blobs exited %d: %s", res.ExitCode, trimErrSnippet(res.Stderr))
		}
		if err := parseBlobOutput(string(res.Stdout), blobs); err != nil {
			return nil, err
		}
	}

	return blobs, nil
}

func planBlobBatches(entries []diffTreeEntry, maxBlobBytes, maxTotalBytes int64) ([][]string, error) {
	var totalBytes int64
	seen := make(map[string]bool)
	var batches [][]string
	var cur []string
	var curBytes int64

	for _, e := range entries {
		if e.status == "D" || e.newMode == code.ModeSubmodule {
			continue
		}
		if e.size > maxBlobBytes {
			return nil, fmt.Errorf("%w: file %q (%d bytes) exceeds workload blob limit %d",
				ErrTooLarge, e.path, e.size, maxBlobBytes)
		}
		totalBytes += e.size
		if maxTotalBytes > 0 && totalBytes > maxTotalBytes {
			return nil, fmt.Errorf("%w: total extracted fix size %d exceeds limit %d",
				ErrTooLarge, totalBytes, maxTotalBytes)
		}
		if seen[e.newOID] {
			continue
		}
		seen[e.newOID] = true

		if len(cur) > 0 && curBytes+e.size > workloadBatchRawBytes {
			batches = append(batches, cur)
			cur = nil
			curBytes = 0
		}
		cur = append(cur, e.newOID)
		curBytes += e.size
	}

	if len(cur) > 0 {
		batches = append(batches, cur)
	}

	return batches, nil
}

func classifyExtractExit(exitCode int, stderr []byte) error {
	msg := trimErrSnippet(stderr)
	switch exitCode {
	case 41, 43:
		return fmt.Errorf("%w: sandbox revision mismatch: %s", ErrMismatch, msg)
	case 42:
		return fmt.Errorf("%w: %s", ErrEmptyFix, msg)
	default:
		return fmt.Errorf("%w: sandbox extraction exited %d: %s", ErrMismatch, exitCode, msg)
	}
}

func trimErrSnippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > maxWorkloadErrSnippet {
		return s[:maxWorkloadErrSnippet] + "..."
	}

	return s
}
