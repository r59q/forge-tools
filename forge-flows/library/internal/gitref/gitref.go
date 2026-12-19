// Package gitref provides shared Git commit SHA normalization and safe
// identifier slugging helpers for forge-flows/library packages.
package gitref

import "strings"

const (
	sha1HexLen   = 40
	sha256HexLen = 64
	maxSlugLen   = 32
)

// NormalizeCommitSHA validates and lowercases a full 40-character SHA-1 or
// 64-character SHA-256 Git commit hash.
func NormalizeCommitSHA(s string) (string, bool) {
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

// SanitizeSlug turns s into a bounded lowercase ASCII slug containing only
// letters, digits, '-' and '_', returning fallback when s has no usable runes.
func SanitizeSlug(s, fallback string) string {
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
		return fallback
	}

	return slug
}

// IsValidBranchPrefix reports whether s is a safe short Git branch prefix
// compatible with Git and forge-code ref rules.
func IsValidBranchPrefix(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "refs/") {
		return false
	}
	if strings.Contains(s, "..") || strings.Contains(s, "//") || strings.Contains(s, "@{") || strings.Contains(s, "%") {
		return false
	}
	if strings.ContainsFunc(s, isBadBranchRune) {
		return false
	}

	trimmed := strings.TrimSuffix(s, "/")
	if trimmed == "" {
		return false
	}
	for seg := range strings.SplitSeq(trimmed, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return false
		}
	}

	return true
}

// IsValidBranchName reports whether s is a safe short Git branch name (without
// a "refs/heads/" prefix) accepted by Git and forge-code.
func IsValidBranchName(s string) bool {
	if !IsValidBranchPrefix(s) || s == "@" {
		return false
	}

	return !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock")
}

func isBadBranchRune(r rune) bool {
	return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
}
