// Package contextmap models repository locations, concepts, and their direct relationships.
package contextmap

import (
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NodeKind identifies what a node represents.
type NodeKind string

const (
	// KindRepository is a repository and the root of its path hierarchy.
	KindRepository NodeKind = "repository"
	// KindFolder is a directory within a repository.
	KindFolder NodeKind = "folder"
	// KindFile is a file within a repository.
	KindFile NodeKind = "file"
	// KindLineRange is a span of lines within a file.
	KindLineRange NodeKind = "line-range"
	// KindConcept is an idea or entity with its own identity and no source location.
	KindConcept NodeKind = "concept"
	// KindBranch is a Git branch within a repository.
	KindBranch NodeKind = "branch"
	// KindTag is a Git tag within a repository.
	KindTag NodeKind = "tag"
	// KindIssue is an issue within a repository.
	KindIssue NodeKind = "issue"
	// KindChange is a pull or merge request within a repository.
	KindChange NodeKind = "change"
	// KindCommit is a Git commit within a repository.
	KindCommit NodeKind = "commit"
	// KindSymbol is a code symbol defined in a file within a repository.
	KindSymbol NodeKind = "symbol"
	// KindPipeline is a CI/CD pipeline execution within a repository.
	KindPipeline NodeKind = "pipeline"
	// KindEvidence is a forge-evidence entry ("<commit>/<name>") within a repository.
	KindEvidence NodeKind = "evidence"
)

// LineRange is a span of one-based line numbers, inclusive at both ends.
type LineRange struct {
	// Start is the first line.
	Start int
	// End is the last line. It can equal Start.
	End int
}

// NodeID is a comparable identity. Its fields depend on Kind.
type NodeID struct {
	// Kind is always required.
	Kind NodeKind
	// Repository is a caller-supplied key, required for every repository-scoped node.
	Repository string
	// Path is a slash-separated, repository-relative path for a folder, file, line range, or symbol.
	Path string
	// Lines is required for a line range, optional for a symbol, and zero for all other kinds.
	Lines LineRange
	// Concept is a location-independent key used only by concept nodes.
	Concept string
	// Ref identifies a typed forge entity within its repository or file:
	// branch/tag name, issue/change number, lowercase commit SHA, symbol name,
	// pipeline ID, or "<commit>/<name>" evidence entry ID.
	Ref string `json:",omitempty"`
}

// Node is a source location, typed forge entity, or concept in the context map.
type Node struct {
	// ID identifies the node independently of its label.
	ID NodeID
	// Label is optional display text.
	Label string
}

// Validate checks that id has valid, well-formed fields for its Kind and zero values
// for all unused fields.
func (id NodeID) Validate() error {
	if id.Kind == KindConcept {
		return id.validateConcept()
	}
	if !validKey(id.Repository) || id.Concept != "" {
		return errors.New("repository-scoped nodes require a valid repository key and an empty concept key")
	}
	if id.Kind != KindLineRange && id.Kind != KindSymbol && id.Lines != (LineRange{}) {
		return errors.New("only line-range and symbol nodes may specify lines")
	}
	return id.validateRepositoryScoped()
}

func (id NodeID) validateConcept() error {
	if !validText(id.Concept) || id.Repository != "" || id.Path != "" || id.Lines != (LineRange{}) || id.Ref != "" {
		return errors.New("concept nodes require a concept key and have no repository, path, lines, or ref")
	}
	return nil
}

func (id NodeID) validateRepositoryScoped() error {
	switch id.Kind {
	case KindRepository:
		return id.validateNoPathOrRef("repository nodes have empty path and ref")
	case KindFolder, KindFile, KindLineRange:
		return id.validateLocation()
	case KindBranch, KindTag:
		return id.validateRefOnly(validRefName, "expected a valid branch or tag ref")
	case KindIssue, KindChange:
		return id.validateRefOnly(validPositiveInt, "expected a positive integer issue or change number")
	case KindCommit:
		return id.validateRefOnly(validCommitSHA, "expected a 4 to 64 character lowercase hex commit SHA")
	case KindSymbol:
		return id.validateSymbol()
	case KindPipeline:
		return id.validateRefOnly(validPipelineID, "expected a non-empty pipeline ID without whitespace")
	case KindEvidence:
		return id.validateRefOnly(validEvidenceRef, "expected an evidence ref formatted as <commit>/<name>")
	default:
		return errors.New("unknown node kind")
	}
}

func (id NodeID) validateNoPathOrRef(msg string) error {
	if id.Path != "" || id.Ref != "" {
		return errors.New(msg)
	}
	return nil
}

func (id NodeID) validateLocation() error {
	if id.Ref != "" {
		return errors.New("location nodes must have an empty ref")
	}
	if !validPath(id.Path) {
		return errors.New("expected a clean repository-relative path")
	}
	if id.Kind == KindLineRange && !validLineRange(id.Lines) {
		return errors.New("expected a one-based line range with start at or before end")
	}
	return nil
}

func (id NodeID) validateSymbol() error {
	if !validPath(id.Path) {
		return errors.New("symbol nodes require a clean repository-relative file path")
	}
	if !validSymbolName(id.Ref) {
		return errors.New("symbol nodes require a non-empty symbol ref")
	}
	if id.Lines != (LineRange{}) && !validLineRange(id.Lines) {
		return errors.New("symbol line range must be one-based with start at or before end")
	}
	return nil
}

func (id NodeID) validateRefOnly(check func(string) bool, msg string) error {
	if id.Path != "" {
		return errors.New("node kind must have an empty path")
	}
	if !check(id.Ref) {
		return errors.New(msg)
	}
	return nil
}

func validLineRange(r LineRange) bool {
	return r.Start >= 1 && r.End >= r.Start
}

func validKey(value string) bool {
	return validText(value) && strings.TrimSpace(value) == value
}

func validText(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func validRefName(value string) bool {
	return validKey(value) && value != "." && value != ".."
}

func validSymbolName(value string) bool {
	return validText(value) && strings.TrimSpace(value) != ""
}

func validPositiveInt(value string) bool {
	if len(value) == 0 || len(value) > 19 || value[0] < '1' || value[0] > '9' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func validCommitSHA(value string) bool {
	if len(value) < 4 || len(value) > 64 {
		return false
	}
	for i := range len(value) {
		ch := value[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func validPipelineID(value string) bool {
	return validText(value) && !strings.ContainsFunc(value, unicode.IsSpace)
}

func validEvidenceRef(value string) bool {
	commit, name, ok := strings.Cut(value, "/")
	if !ok || !validCommitSHA(commit) {
		return false
	}
	if !validText(name) || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	return !strings.ContainsFunc(name, unicode.IsSpace) && name != "."
}

func validPath(name string) bool {
	return name != "" && name != "." && name != ".." && !path.IsAbs(name) &&
		!strings.HasPrefix(name, "../") && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl) && path.Clean(name) == name
}

func (id NodeID) parent() NodeID {
	switch id.Kind {
	case KindFolder, KindFile:
		dir := path.Dir(id.Path)
		if dir == "." {
			return NodeID{Kind: KindRepository, Repository: id.Repository}
		}
		return NodeID{Kind: KindFolder, Repository: id.Repository, Path: dir}
	case KindLineRange, KindSymbol:
		return NodeID{Kind: KindFile, Repository: id.Repository, Path: id.Path}
	case KindBranch, KindTag, KindIssue, KindChange, KindCommit, KindPipeline, KindEvidence:
		return NodeID{Kind: KindRepository, Repository: id.Repository}
	default:
		return NodeID{}
	}
}
