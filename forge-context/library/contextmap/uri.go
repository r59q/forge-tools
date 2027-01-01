package contextmap

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// URIScheme is the URI scheme used for canonical forge-context node identities.
const URIScheme = "forge"

// URI returns the deterministic canonical forge:// URI for id.
// It returns an error when id fails validation.
func (id NodeID) URI() (string, error) {
	if err := id.Validate(); err != nil {
		return "", err
	}

	prefix := URIScheme + "://" + string(id.Kind) + "/"
	if id.Kind == KindConcept {
		return prefix + escapeSegment(id.Concept), nil
	}

	repo := escapeSegment(id.Repository)
	switch id.Kind {
	case KindRepository:
		return prefix + repo, nil
	case KindFolder, KindFile:
		return prefix + repo + "/" + escapePath(id.Path), nil
	case KindLineRange:
		return prefix + repo + "/" + escapePath(id.Path) + "#" + formatLineFragment(id.Lines), nil
	case KindBranch, KindTag, KindIssue, KindChange, KindCommit, KindPipeline:
		return prefix + repo + "/" + escapeSegment(id.Ref), nil
	case KindSymbol:
		return formatSymbolURI(prefix, repo, id), nil
	case KindEvidence:
		commit, name, _ := strings.Cut(id.Ref, "/")
		return prefix + repo + "/" + commit + "/" + escapeSegment(name), nil
	default:
		return "", errors.New("unknown node kind")
	}
}

func formatSymbolURI(prefix, repo string, id NodeID) string {
	base := prefix + repo + "/" + escapePath(id.Path)
	if id.Lines != (LineRange{}) {
		base += "?lines=" + formatLinesQuery(id.Lines)
	}
	return base + "#" + escapeSegment(id.Ref)
}

func formatLineFragment(r LineRange) string {
	if r.Start == r.End {
		return fmt.Sprintf("L%d", r.Start)
	}
	return fmt.Sprintf("L%d-L%d", r.Start, r.End)
}

func formatLinesQuery(r LineRange) string {
	if r.Start == r.End {
		return strconv.Itoa(r.Start)
	}
	return fmt.Sprintf("%d-%d", r.Start, r.End)
}

// ParseURI parses a canonical forge:// URI into a validated NodeID.
func ParseURI(raw string) (NodeID, error) {
	if !strings.HasPrefix(raw, URIScheme+"://") {
		return NodeID{}, fmt.Errorf("forge URI must start with %s://", URIScheme)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return NodeID{}, fmt.Errorf("parse forge URI: %w", err)
	}
	if parsed.User != nil || parsed.Opaque != "" || parsed.Port() != "" {
		return NodeID{}, errors.New("forge URI must not contain userinfo, opaque data, or a port")
	}

	segments, err := parsePathSegments(parsed.EscapedPath())
	if err != nil {
		return NodeID{}, err
	}

	id, err := buildNodeID(NodeKind(parsed.Host), segments, parsed, raw)
	if err != nil {
		return NodeID{}, err
	}
	if err := id.Validate(); err != nil {
		return NodeID{}, fmt.Errorf("invalid forge URI node: %w", err)
	}
	return id, nil
}

func buildNodeID(kind NodeKind, segments []string, parsed *url.URL, raw string) (NodeID, error) {
	if kind != KindSymbol && (parsed.RawQuery != "" || parsed.ForceQuery) {
		return NodeID{}, fmt.Errorf("forge URI for %s must not contain query parameters", kind)
	}
	if kind != KindLineRange && kind != KindSymbol && strings.Contains(raw, "#") {
		return NodeID{}, fmt.Errorf("forge URI for %s must not contain a fragment", kind)
	}

	switch kind {
	case KindConcept:
		return parseSingleSegment(kind, segments, func(v string) NodeID { return NodeID{Kind: KindConcept, Concept: v} })
	case KindRepository:
		return parseSingleSegment(kind, segments, func(v string) NodeID { return NodeID{Kind: KindRepository, Repository: v} })
	case KindFolder, KindFile:
		return parsePathNode(kind, segments)
	case KindLineRange:
		return parseLineRangeNode(segments, parsed.Fragment)
	case KindBranch, KindTag, KindIssue, KindChange, KindCommit, KindPipeline:
		return parseRepoRefNode(kind, segments)
	case KindSymbol:
		return parseSymbolNode(segments, parsed)
	case KindEvidence:
		return parseEvidenceNode(segments)
	default:
		return NodeID{}, fmt.Errorf("unknown forge URI node kind %q", kind)
	}
}

func parseSingleSegment(kind NodeKind, segments []string, build func(string) NodeID) (NodeID, error) {
	if len(segments) != 1 {
		return NodeID{}, fmt.Errorf("forge URI for %s requires exactly 1 path segment", kind)
	}
	return build(segments[0]), nil
}

func joinCleanPath(segments []string) (string, error) {
	for _, seg := range segments {
		if strings.ContainsRune(seg, '/') {
			return "", errors.New("file path segments must not contain encoded slashes")
		}
	}
	return strings.Join(segments, "/"), nil
}

func parsePathNode(kind NodeKind, segments []string) (NodeID, error) {
	if len(segments) < 2 {
		return NodeID{}, fmt.Errorf("forge URI for %s requires repository and path segments", kind)
	}
	filePath, err := joinCleanPath(segments[1:])
	if err != nil {
		return NodeID{}, err
	}
	return NodeID{Kind: kind, Repository: segments[0], Path: filePath}, nil
}

func parseLineRangeNode(segments []string, fragment string) (NodeID, error) {
	if len(segments) < 2 {
		return NodeID{}, errors.New("forge URI for line-range requires repository and path segments")
	}
	filePath, err := joinCleanPath(segments[1:])
	if err != nil {
		return NodeID{}, err
	}
	lines, err := parseLineFragment(fragment)
	if err != nil {
		return NodeID{}, err
	}
	return NodeID{Kind: KindLineRange, Repository: segments[0], Path: filePath, Lines: lines}, nil
}

func parseRepoRefNode(kind NodeKind, segments []string) (NodeID, error) {
	if len(segments) != 2 {
		return NodeID{}, fmt.Errorf("forge URI for %s requires repository and ref segments", kind)
	}
	return NodeID{Kind: kind, Repository: segments[0], Ref: segments[1]}, nil
}

func parseSymbolNode(segments []string, parsed *url.URL) (NodeID, error) {
	if len(segments) < 2 {
		return NodeID{}, errors.New("forge URI for symbol requires repository and file path segments")
	}
	filePath, err := joinCleanPath(segments[1:])
	if err != nil {
		return NodeID{}, err
	}
	rawFragment := parsed.EscapedFragment()
	if rawFragment == "" {
		return NodeID{}, errors.New("forge URI for symbol requires a fragment identifying the symbol")
	}
	symbolName, err := url.PathUnescape(rawFragment)
	if err != nil {
		return NodeID{}, fmt.Errorf("unescape symbol fragment: %w", err)
	}
	lines, err := parseSymbolQuery(parsed.RawQuery, parsed.ForceQuery)
	if err != nil {
		return NodeID{}, err
	}
	return NodeID{
		Kind:       KindSymbol,
		Repository: segments[0],
		Path:       filePath,
		Lines:      lines,
		Ref:        symbolName,
	}, nil
}

func parseEvidenceNode(segments []string) (NodeID, error) {
	if len(segments) != 3 {
		return NodeID{}, errors.New("forge URI for evidence requires repository, commit, and entry name segments")
	}
	return NodeID{Kind: KindEvidence, Repository: segments[0], Ref: segments[1] + "/" + segments[2]}, nil
}

func parsePathSegments(escapedPath string) ([]string, error) {
	if !strings.HasPrefix(escapedPath, "/") || len(escapedPath) == 1 {
		return nil, errors.New("forge URI requires a non-empty path")
	}
	parts := strings.Split(escapedPath[1:], "/")
	segments := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			return nil, errors.New("forge URI must not contain empty path segments")
		}
		decoded, err := url.PathUnescape(part)
		if err != nil {
			return nil, fmt.Errorf("unescape path segment: %w", err)
		}
		segments[i] = decoded
	}
	return segments, nil
}

func parseLineFragment(fragment string) (LineRange, error) {
	rest, ok := strings.CutPrefix(fragment, "L")
	if !ok || rest == "" {
		return LineRange{}, errors.New("line-range fragment must be #L<start> or #L<start>-L<end>")
	}
	return parseLineRangeSpec(rest, "-L")
}

func parseSymbolQuery(rawQuery string, forceQuery bool) (LineRange, error) {
	if rawQuery == "" {
		if forceQuery {
			return LineRange{}, errors.New("symbol URI has an empty query")
		}
		return LineRange{}, nil
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return LineRange{}, fmt.Errorf("parse symbol query: %w", err)
	}
	if len(values) != 1 || len(values["lines"]) != 1 {
		return LineRange{}, errors.New("symbol URI only supports a single lines query parameter")
	}
	return parseLineRangeSpec(values.Get("lines"), "-")
}

func parseLineRangeSpec(spec, sep string) (LineRange, error) {
	startStr, endStr, hasRange := strings.Cut(spec, sep)
	start, err := parseLineNumber(startStr)
	if err != nil {
		return LineRange{}, err
	}
	if !hasRange {
		return LineRange{Start: start, End: start}, nil
	}
	end, err := parseLineNumber(endStr)
	if err != nil {
		return LineRange{}, err
	}
	return LineRange{Start: start, End: end}, nil
}

func parseLineNumber(raw string) (int, error) {
	if !validPositiveInt(raw) {
		return 0, fmt.Errorf("invalid line number %q", raw)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("invalid line number %q", raw)
	}
	return n, nil
}

// escapeSegment percent-encodes a URI segment, also escaping parentheses so canonical
// forge:// URIs are safe inside Markdown [label](destination) links.
func escapeSegment(value string) string {
	escaped := url.PathEscape(value)
	if !strings.ContainsAny(escaped, "()") {
		return escaped
	}
	replacer := strings.NewReplacer("(", "%28", ")", "%29")
	return replacer.Replace(escaped)
}

func escapePath(filePath string) string {
	parts := strings.Split(filePath, "/")
	for i, part := range parts {
		parts[i] = escapeSegment(part)
	}
	return strings.Join(parts, "/")
}
