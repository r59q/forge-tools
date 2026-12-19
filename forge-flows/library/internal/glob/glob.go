// Package glob implements repository and branch glob pattern validation and
// matching shared by forge-flows packages.
package glob

import (
	"path"
	"strings"
)

// Validate checks that pattern is syntactically valid for Match.
func Validate(pattern string) error {
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return err
		}
	}

	return nil
}

// Match reports whether value matches pattern. It supports path.Match segment
// syntax plus "**" multi-segment wildcards. When foldCase is true, matching is
// case-insensitive.
func Match(pattern, value string, foldCase bool) bool {
	if foldCase {
		pattern = strings.ToLower(pattern)
		value = strings.ToLower(value)
	}
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, value)
		return err == nil && ok
	}

	return matchDoublestar(strings.Split(pattern, "/"), strings.Split(value, "/"))
}

// MatchAny reports whether value matches any pattern in patterns. An empty
// patterns slice matches every value (including empty strings).
func MatchAny(patterns []string, value string, foldCase bool) bool {
	if len(patterns) == 0 {
		return true
	}
	if value == "" {
		return false
	}

	for _, pat := range patterns {
		if Match(pat, value, foldCase) {
			return true
		}
	}

	return false
}

func matchDoublestar(pSegs, vSegs []string) bool {
	pLen, vLen := len(pSegs), len(vSegs)
	prev := make([]bool, vLen+1)
	prev[0] = true

	for i := 1; i <= pLen; i++ {
		cur := make([]bool, vLen+1)
		seg := pSegs[i-1]
		trailing := seg == "**" && i == pLen && pLen > 1

		for j := 0; j <= vLen; j++ {
			cur[j] = matchSegmentCell(seg, trailing, vSegs, j, prev, cur)
		}
		prev = cur
	}

	return prev[vLen]
}

func matchSegmentCell(seg string, trailing bool, vSegs []string, j int, prev, cur []bool) bool {
	if seg == "**" {
		if trailing {
			return j > 0 && (prev[j-1] || cur[j-1])
		}
		return prev[j] || (j > 0 && cur[j-1])
	}
	if j == 0 || !prev[j-1] {
		return false
	}

	ok, err := path.Match(seg, vSegs[j-1])
	return err == nil && ok
}
