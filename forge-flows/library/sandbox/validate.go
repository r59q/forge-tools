package sandbox

import (
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const (
	sha1HexLen   = 40
	sha256HexLen = 64
	maxSlugLen   = 32
)

type validatedRequest struct {
	vendor     string
	segment    environments.Segment
	expiresAt  *time.Time
	commit     string
	branch     string
	repository string
	connection string
	checkout   bool
}

func validateOptions(opts Options) error {
	if opts.Broker == nil {
		return fmt.Errorf("%w: environment broker is required", ErrInvalid)
	}
	if opts.RequiredIsolation != IsolationAny &&
		opts.RequiredIsolation != IsolationContainer &&
		opts.RequiredIsolation != IsolationVM {
		return fmt.Errorf("%w: unsupported required isolation %q", ErrInvalid, opts.RequiredIsolation)
	}
	if opts.PollInterval < 0 || opts.ReadyTimeout < 0 || opts.CleanupTimeout < 0 {
		return fmt.Errorf("%w: timeouts and intervals must not be negative", ErrInvalid)
	}
	if opts.MaxBundleBytes < 0 || opts.MaxBundleBytes > environments.MaxWorkloadFileBytes {
		return fmt.Errorf("%w: max bundle bytes must be between 0 and %d", ErrInvalid, environments.MaxWorkloadFileBytes)
	}
	if opts.WorkDirRoot != "" && !isSafeWorkDirRoot(opts.WorkDirRoot) {
		return fmt.Errorf("%w: invalid work dir root %q", ErrInvalid, opts.WorkDirRoot)
	}
	if opts.DefaultVendor != "" && !isValidToken(opts.DefaultVendor) {
		return fmt.Errorf("%w: invalid default vendor %q", ErrInvalid, opts.DefaultVendor)
	}

	return nil
}

func (p *Provisioner) validateRequest(req stage.SandboxRequest) (validatedRequest, error) {
	if err := req.Run.Validate(); err != nil {
		return validatedRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if strings.TrimSpace(req.NodeID) == "" || strings.TrimSpace(req.NodeID) != req.NodeID {
		return validatedRequest{}, fmt.Errorf("%w: node id is required", ErrInvalid)
	}
	if err := req.Trigger.Validate(); err != nil {
		return validatedRequest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	vendor, segment, expiresAt, err := p.resolveProvisionPolicy(req.Config)
	if err != nil {
		return validatedRequest{}, err
	}
	if err := validateConfigFields(req.Config); err != nil {
		return validatedRequest{}, err
	}

	repo, branch, commit, err := validateTriggerTarget(req.Trigger, req.Config.Checkout)
	if err != nil {
		return validatedRequest{}, err
	}
	if req.Config.Checkout && p.revisions == nil {
		return validatedRequest{}, fmt.Errorf("%w: revision source is required when checkout is enabled", ErrInvalid)
	}

	return validatedRequest{
		vendor:     vendor,
		segment:    segment,
		expiresAt:  expiresAt,
		commit:     commit,
		branch:     branch,
		repository: repo,
		connection: strings.TrimSpace(req.Trigger.Connection),
		checkout:   req.Config.Checkout,
	}, nil
}

func (p *Provisioner) resolveProvisionPolicy(cfg blueprint.SandboxConfig) (string, environments.Segment, *time.Time, error) {
	vendor := strings.TrimSpace(cfg.Vendor)
	if vendor == "" {
		vendor = p.defaultVendor
	}
	if vendor == "" || !isValidToken(vendor) {
		return "", "", nil, fmt.Errorf("%w: sandbox vendor is required", ErrInvalid)
	}

	segment := environments.Segment(cfg.Segment)
	if segment == "" {
		segment = environments.SegmentOnDemand
	}
	if segment != environments.SegmentOnDemand && segment != environments.SegmentStable {
		return "", "", nil, fmt.Errorf("%w: unsupported sandbox segment %q", ErrInvalid, cfg.Segment)
	}

	if cfg.TTLMinutes < 0 {
		return "", "", nil, fmt.Errorf("%w: ttl_minutes must not be negative", ErrInvalid)
	}
	if segment == environments.SegmentStable && cfg.TTLMinutes > 0 {
		return "", "", nil, fmt.Errorf("%w: ttl_minutes is forbidden for stable sandboxes", ErrInvalid)
	}

	var expiresAt *time.Time
	if segment == environments.SegmentOnDemand {
		ttl := p.defaultTTL
		if cfg.TTLMinutes > 0 {
			ttl = time.Duration(cfg.TTLMinutes) * time.Minute
		}
		if ttl > 0 {
			exp := p.now().Add(ttl)
			expiresAt = &exp
		}
	}

	return vendor, segment, expiresAt, nil
}

func validateConfigFields(cfg blueprint.SandboxConfig) error {
	if strings.TrimSpace(cfg.Image) == "" && strings.TrimSpace(cfg.Profile) == "" {
		return fmt.Errorf("%w: sandbox config must set image or profile", ErrInvalid)
	}
	for _, s := range []string{cfg.Image, cfg.Profile, cfg.Region} {
		if s != "" && (strings.TrimSpace(s) != s || !isPrintable(s)) {
			return fmt.Errorf("%w: sandbox config fields must be trimmed printable text", ErrInvalid)
		}
	}
	for k, v := range cfg.Labels {
		if k == "" || strings.TrimSpace(k) != k || !isPrintable(k) || !isPrintable(v) {
			return fmt.Errorf("%w: invalid sandbox label %q", ErrInvalid, k)
		}
		if strings.HasPrefix(strings.ToLower(k), "forge-flows/") {
			return fmt.Errorf("%w: label %q uses reserved prefix forge-flows/", ErrInvalid, k)
		}
	}

	return nil
}

func validateTriggerTarget(trig stage.TriggerContext, requireCommit bool) (repo, branch, commit string, err error) {
	repo = strings.TrimSpace(trig.Repository)
	if !isSafeRepoPath(repo) {
		return "", "", "", fmt.Errorf("%w: invalid trigger repository %q", ErrInvalid, trig.Repository)
	}

	branch = strings.TrimSpace(trig.Branch)
	if branch != "" && !isSafeBranchName(branch) {
		return "", "", "", fmt.Errorf("%w: invalid trigger branch %q", ErrInvalid, trig.Branch)
	}

	rawCommit := strings.TrimSpace(trig.Commit)
	if rawCommit == "" {
		if requireCommit {
			return "", "", "", fmt.Errorf("%w: trigger commit SHA is required for checkout", ErrInvalid)
		}
		return repo, branch, "", nil
	}

	commit, ok := normalizeCommitSHA(rawCommit)
	if !ok {
		return "", "", "", fmt.Errorf("%w: trigger commit %q must be a 40- or 64-character hex SHA", ErrInvalid, trig.Commit)
	}

	return repo, branch, commit, nil
}

func normalizeCommitSHA(s string) (string, bool) {
	if len(s) != sha1HexLen && len(s) != sha256HexLen {
		return "", false
	}
	lower := strings.ToLower(s)
	for i := range len(lower) {
		c := lower[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return "", false
		}
	}

	return lower, true
}

func isSafeRepoPath(s string) bool {
	if s == "" || strings.Contains(s, "://") || strings.ContainsRune(s, '@') || strings.ContainsAny(s, " \t\r\n\x00\\") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.HasPrefix(s, "-") {
		return false
	}

	parts := strings.Split(s, "/")
	if len(parts) < 2 {
		return false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || !isPrintable(seg) {
			return false
		}
	}

	return true
}

func isSafeBranchName(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "-") ||
		strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") ||
		strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}

	return !strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
	})
}

func isSafeWorkDirRoot(p string) bool {
	if strings.TrimSpace(p) != p || strings.ContainsAny(p, "\x00\r\n\\") || !isPrintable(p) {
		return false
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return false
	}

	return true
}

func isValidToken(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n") && isPrintable(s)
}

func isPrintable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	b.Grow(min(len(s), maxSlugLen))
	for _, r := range strings.ToLower(s) {
		if b.Len() >= maxSlugLen {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}

	slug := strings.Trim(b.String(), "-_")
	if slug == "" {
		return "run"
	}

	return slug
}
