package gitref_test

import (
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/internal/gitref"
)

func TestNormalizeCommitSHA(t *testing.T) {
	sha1 := strings.Repeat("A", 40)
	if got, ok := gitref.NormalizeCommitSHA(sha1); !ok || got != strings.Repeat("a", 40) {
		t.Fatalf("NormalizeCommitSHA(sha1) = %q, %v", got, ok)
	}

	sha256 := strings.Repeat("F", 64)
	if got, ok := gitref.NormalizeCommitSHA(sha256); !ok || got != strings.Repeat("f", 64) {
		t.Fatalf("NormalizeCommitSHA(sha256) = %q, %v", got, ok)
	}

	for _, bad := range []string{"", "deadbeef", strings.Repeat("g", 40), strings.Repeat("a", 41)} {
		if got, ok := gitref.NormalizeCommitSHA(bad); ok || got != "" {
			t.Errorf("NormalizeCommitSHA(%q) = %q, %v, want false", bad, got, ok)
		}
	}
}

func TestSanitizeSlug(t *testing.T) {
	if got := gitref.SanitizeSlug("Run/42: Fix!", "run"); got != "run-42--fix" {
		t.Fatalf("SanitizeSlug = %q, want run-42--fix", got)
	}
	if got := gitref.SanitizeSlug("///", "fallback"); got != "fallback" {
		t.Fatalf("SanitizeSlug(empty) = %q, want fallback", got)
	}
	if got := gitref.SanitizeSlug(strings.Repeat("a", 50), "run"); len(got) != 32 {
		t.Fatalf("SanitizeSlug(long) len = %d, want 32", len(got))
	}
}

func TestBranchValidation(t *testing.T) {
	for _, good := range []string{"flow/deploy-fix/", "forge-flows/fix-", "fix"} {
		if !gitref.IsValidBranchPrefix(good) {
			t.Errorf("IsValidBranchPrefix(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "/", "-bad", "refs/heads/main", "a..b", "a//b", "a@{0}", "a%20b", ".hidden/", "a.lock/"} {
		if gitref.IsValidBranchPrefix(bad) {
			t.Errorf("IsValidBranchPrefix(%q) = true, want false", bad)
		}
	}

	for _, good := range []string{"main", "release/v1.0", "flow/deploy-fix/run-1"} {
		if !gitref.IsValidBranchName(good) {
			t.Errorf("IsValidBranchName(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "@", "flow/", "main.", "main.lock", "refs/heads/main", "bad name", "a:b"} {
		if gitref.IsValidBranchName(bad) {
			t.Errorf("IsValidBranchName(%q) = true, want false", bad)
		}
	}
}
