package contextmap

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxExcerptBytes is the maximum length of an Occurrence excerpt in UTF-8 bytes.
const MaxExcerptBytes = 512

// LinkKind names a direct relationship. Callers can define additional kinds.
type LinkKind string

const (
	// LinkContains points from an immediate source container to its child location.
	LinkContains LinkKind = "contains"
	// LinkChanges points from a node representing a change to an affected node.
	LinkChanges LinkKind = "changes"
	// LinkSupportedBy points from a concept to a node providing evidence for it.
	LinkSupportedBy LinkKind = "supported-by"
	// LinkGroups points from a broader concept to an immediate narrower concept.
	LinkGroups LinkKind = "groups"
	// LinkReferences points from a source node to a node it mentions or links to.
	LinkReferences LinkKind = "references"
)

// Occurrence describes where a source node mentions a destination node.
// Byte offsets are zero-based UTF-8 byte indices [ByteStart, ByteEnd).
// Lines are one-based and columns are zero-based UTF-16 code units with an
// exclusive end column.
type Occurrence struct {
	// ByteStart is the inclusive UTF-8 byte offset of the mention.
	ByteStart int `json:",omitempty"`
	// ByteEnd is the exclusive UTF-8 byte offset of the mention.
	ByteEnd int `json:",omitempty"`
	// StartLine is the one-based starting line number.
	StartLine int `json:",omitempty"`
	// StartColumn is the zero-based starting UTF-16 column.
	StartColumn int `json:",omitempty"`
	// EndLine is the one-based ending line number.
	EndLine int `json:",omitempty"`
	// EndColumn is the zero-based exclusive ending UTF-16 column.
	EndColumn int `json:",omitempty"`
	// Excerpt is a bounded short text snippet surrounding the mention.
	Excerpt string `json:",omitempty"`
}

// IsZero reports whether the occurrence carries no position or excerpt metadata.
func (o Occurrence) IsZero() bool {
	return o == (Occurrence{})
}

// Validate checks that the occurrence coordinates and excerpt are well-formed
// and within MaxExcerptBytes. A zero Occurrence is valid.
func (o Occurrence) Validate() error {
	if o.IsZero() {
		return nil
	}
	if len(o.Excerpt) > MaxExcerptBytes {
		return fmt.Errorf("occurrence excerpt exceeds %d bytes", MaxExcerptBytes)
	}
	if !utf8.ValidString(o.Excerpt) || strings.ContainsRune(o.Excerpt, '\x00') {
		return errors.New("occurrence excerpt must be valid UTF-8 without NUL bytes")
	}
	return o.validateSpan()
}

func (o Occurrence) validateSpan() error {
	noSpan := o.ByteStart == 0 && o.ByteEnd == 0 &&
		o.StartLine == 0 && o.StartColumn == 0 &&
		o.EndLine == 0 && o.EndColumn == 0
	if noSpan {
		return nil
	}
	if o.ByteStart < 0 || o.ByteEnd < o.ByteStart {
		return errors.New("occurrence byte offsets must satisfy 0 <= start <= end")
	}
	if o.StartLine < 1 || o.EndLine < o.StartLine {
		return errors.New("occurrence lines must be one-based with start at or before end")
	}
	if o.StartColumn < 0 || o.EndColumn < 0 {
		return errors.New("occurrence columns must be non-negative")
	}
	if o.StartLine == o.EndLine && o.EndColumn < o.StartColumn {
		return errors.New("occurrence end column precedes start column on the same line")
	}
	return nil
}

// Link is a typed, directed relationship between two nodes in the graph.
type Link struct {
	// Kind is a non-empty relationship type.
	Kind LinkKind
	// From is the source node's identity.
	From NodeID
	// To is the destination node's identity.
	To NodeID
	// Occurrence optionally records where From mentions To for LinkReferences edges.
	Occurrence Occurrence `json:",omitzero"`
}

// Validate checks that link has a non-empty kind, valid endpoints, valid containment
// when Kind is LinkContains, and valid occurrence metadata on reference links.
func (l Link) Validate() error {
	if l.Kind == "" {
		return errors.New("missing link kind")
	}
	if err := l.From.Validate(); err != nil {
		return fmt.Errorf("source node: %w", err)
	}
	if err := l.To.Validate(); err != nil {
		return fmt.Errorf("destination node: %w", err)
	}
	if l.Kind == LinkContains && l.To.parent() != l.From {
		return errors.New("source node is not the destination's immediate container")
	}
	if !l.Occurrence.IsZero() && l.Kind != LinkReferences {
		return errors.New("occurrence metadata is only supported on reference links")
	}
	return l.Occurrence.Validate()
}

// Graph is a read-only collection of nodes and direct links. Its zero value is empty.
type Graph struct {
	nodes    []Node
	links    []Link
	index    map[NodeID]int
	incident map[NodeID][]int
}

// NewGraph copies nodes and links in input order. It rejects invalid or duplicate
// node IDs, missing endpoints, empty link kinds, and invalid containment links.
func NewGraph(nodes []Node, links []Link) (*Graph, error) {
	index := make(map[NodeID]int, len(nodes))
	for i, node := range nodes {
		if err := node.ID.Validate(); err != nil {
			return nil, fmt.Errorf("node %d: %w", i, err)
		}
		if _, exists := index[node.ID]; exists {
			return nil, fmt.Errorf("node %d: duplicate ID", i)
		}
		index[node.ID] = i
	}
	incident := make(map[NodeID][]int)
	for i, link := range links {
		if err := validateLink(link, index); err != nil {
			return nil, fmt.Errorf("link %d: %w", i, err)
		}
		incident[link.From] = append(incident[link.From], i)
		if link.To != link.From {
			incident[link.To] = append(incident[link.To], i)
		}
	}
	return &Graph{nodes: slices.Clone(nodes), links: slices.Clone(links), index: index, incident: incident}, nil
}

func validateLink(link Link, index map[NodeID]int) error {
	if link.Kind == "" {
		return errors.New("missing link kind")
	}
	if _, exists := index[link.From]; !exists {
		return errors.New("source node is missing")
	}
	if _, exists := index[link.To]; !exists {
		return errors.New("destination node is missing")
	}
	if link.Kind == LinkContains && link.To.parent() != link.From {
		return errors.New("source node is not the destination's immediate container")
	}
	if !link.Occurrence.IsZero() && link.Kind != LinkReferences {
		return errors.New("occurrence metadata is only supported on reference links")
	}
	return link.Occurrence.Validate()
}

// Node returns the node with the given ID, if present.
func (g *Graph) Node(id NodeID) (Node, bool) {
	i, found := g.index[id]
	if !found {
		return Node{}, false
	}
	return g.nodes[i], true
}

// Nodes returns a copy of the nodes in input order.
func (g *Graph) Nodes() []Node {
	return slices.Clone(g.nodes)
}

// Links returns a copy of the direct links in input order.
func (g *Graph) Links() []Link {
	return slices.Clone(g.links)
}
