// Package contextstore persists forge-context nodes, links, and mention occurrences
// to support atomic re-indexing, backlink queries, and bounded neighborhood views.
package contextstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

// Default and maximum query bounds.
const (
	// DefaultLinkLimit is the default maximum number of links returned by ForwardLinks and Backlinks.
	DefaultLinkLimit = 200
	// MaxLinkLimit is the hard upper bound for ForwardLinks and Backlinks queries.
	MaxLinkLimit = 5000
	// DefaultMaxDepth is the default hop limit for ExpandedView.
	DefaultMaxDepth = 3
	// DefaultMaxNodes is the default node limit for DirectView and ExpandedView.
	DefaultMaxNodes = 250
	// DefaultMaxLinks is the default link limit for DirectView and ExpandedView.
	DefaultMaxLinks = 1000
)

// Sentinel errors returned by Store implementations. Match with errors.Is.
var (
	// ErrInvalid reports an invalid node, link, query option, or store configuration.
	ErrInvalid = errors.New("contextstore: invalid argument")
	// ErrStorage reports an underlying database or I/O failure.
	ErrStorage = errors.New("contextstore: storage failed")
)

// LinkQuery filters and paginates forward-link and backlink queries.
type LinkQuery struct {
	// Kind restricts results to one link kind when non-empty.
	Kind contextmap.LinkKind
	// Limit bounds the number of returned records. Zero uses DefaultLinkLimit.
	Limit int
	// Offset skips this many matching records.
	Offset int
}

// LinkRecord pairs a stored link with its resolved source and destination nodes.
type LinkRecord struct {
	// Link is the stored directed edge, including any Occurrence metadata.
	Link contextmap.Link `json:"link"`
	// From is the resolved source node.
	From contextmap.Node `json:"from"`
	// To is the resolved destination node.
	To contextmap.Node `json:"to"`
}

// ViewOptions bounds DirectView and ExpandedView neighborhood traversal.
type ViewOptions struct {
	// MaxDepth limits hop distance from the focus in ExpandedView.
	// Ignored by DirectView (always 1). Zero uses DefaultMaxDepth.
	MaxDepth int
	// MaxNodes bounds total returned nodes including the focus. Zero uses DefaultMaxNodes.
	MaxNodes int
	// MaxLinks bounds total returned links. Zero uses DefaultMaxLinks.
	MaxLinks int
	// LinkKinds restricts traversal to these link kinds when non-empty.
	LinkKinds []contextmap.LinkKind
}

// ViewResult pairs a focused contextmap.View with a truncation indicator.
type ViewResult struct {
	contextmap.View
	// Truncated is true when MaxDepth, MaxNodes, or MaxLinks stopped traversal
	// before every reachable node and incident link was included.
	Truncated bool `json:"truncated,omitempty"`
}

// Store persists contextmap nodes and directed links with occurrence metadata.
// Implementations must be safe for concurrent use.
type Store interface {
	// UpsertNodes inserts or updates node labels for each validated node.
	UpsertNodes(ctx context.Context, nodes []contextmap.Node) error
	// Node returns the stored node for id, if present.
	Node(ctx context.Context, id contextmap.NodeID) (contextmap.Node, bool, error)
	// DeleteNode removes id and all incident links. Deleting an absent node succeeds.
	DeleteNode(ctx context.Context, id contextmap.NodeID) error
	// ReplaceOutgoingLinks atomically replaces outgoing links from source (filtered by kind
	// when non-empty, or all outgoing links when kind is empty) with links. It upserts
	// source and target nodes inside the same transaction.
	ReplaceOutgoingLinks(
		ctx context.Context,
		source contextmap.Node,
		kind contextmap.LinkKind,
		targets []contextmap.Node,
		links []contextmap.Link,
	) error
	// ForwardLinks returns outgoing links from the given node.
	ForwardLinks(ctx context.Context, from contextmap.NodeID, opts LinkQuery) ([]LinkRecord, error)
	// Backlinks returns incoming links pointing to the given node, including excerpts.
	Backlinks(ctx context.Context, to contextmap.NodeID, opts LinkQuery) ([]LinkRecord, error)
	// DirectView returns the focus node, immediate neighbors, and incident links within bounds.
	DirectView(ctx context.Context, focus contextmap.NodeID, opts ViewOptions) (ViewResult, bool, error)
	// ExpandedView returns nodes and links reachable from focus within depth, node, and link bounds.
	ExpandedView(ctx context.Context, focus contextmap.NodeID, opts ViewOptions) (ViewResult, bool, error)
}

func normalizeLinkQuery(opts LinkQuery) (LinkQuery, error) {
	if opts.Limit < 0 || opts.Limit > MaxLinkLimit {
		return LinkQuery{}, fmt.Errorf("limit %d out of range [0, %d]: %w", opts.Limit, MaxLinkLimit, ErrInvalid)
	}
	if opts.Offset < 0 {
		return LinkQuery{}, fmt.Errorf("negative offset %d: %w", opts.Offset, ErrInvalid)
	}
	if opts.Limit == 0 {
		opts.Limit = DefaultLinkLimit
	}
	return opts, nil
}

func normalizeViewOptions(opts ViewOptions, expand bool) (ViewOptions, error) {
	if opts.MaxDepth < 0 || opts.MaxNodes < 0 || opts.MaxLinks < 0 {
		return ViewOptions{}, fmt.Errorf("view bounds must be non-negative: %w", ErrInvalid)
	}
	for _, kind := range opts.LinkKinds {
		if kind == "" {
			return ViewOptions{}, fmt.Errorf("view link kind filter must not contain empty kinds: %w", ErrInvalid)
		}
	}
	if !expand {
		opts.MaxDepth = 1
	} else if opts.MaxDepth == 0 {
		opts.MaxDepth = DefaultMaxDepth
	}
	if opts.MaxNodes == 0 {
		opts.MaxNodes = DefaultMaxNodes
	}
	if opts.MaxLinks == 0 {
		opts.MaxLinks = DefaultMaxLinks
	}
	return opts, nil
}
