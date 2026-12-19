package glob_test

import (
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/internal/glob"
)

func TestValidateAndMatch(t *testing.T) {
	if err := glob.Validate("acme/**"); err != nil {
		t.Fatalf("Validate valid pattern: %v", err)
	}
	if err := glob.Validate("acme/[bad"); err == nil {
		t.Fatal("Validate invalid pattern: expected error")
	}

	cases := []struct {
		pattern  string
		value    string
		foldCase bool
		want     bool
	}{
		{"acme/app", "ACME/APP", true, true},
		{"acme/app", "ACME/APP", false, false},
		{"acme/*", "acme/app", true, true},
		{"acme/**", "acme/sub/app", true, true},
		{"release/**", "release/v1/hotfix", false, true},
		{"release/**", "release", false, false},
		{"**/deploy", "team/sub/deploy", false, true},
	}

	for _, tc := range cases {
		got := glob.Match(tc.pattern, tc.value, tc.foldCase)
		if got != tc.want {
			t.Errorf("Match(%q, %q, %v) = %v, want %v", tc.pattern, tc.value, tc.foldCase, got, tc.want)
		}
	}

	if !glob.MatchAny(nil, "", false) {
		t.Error("MatchAny with empty patterns should match")
	}
	if glob.MatchAny([]string{"main"}, "", false) {
		t.Error("MatchAny with non-empty patterns should reject empty value")
	}
}
