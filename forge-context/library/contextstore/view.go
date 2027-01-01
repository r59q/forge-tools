package contextstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

type incidentEdge struct {
	rowID   int64
	fromURI string
	toURI   string
	record  LinkRecord
}

// DirectView returns the focus node, immediate neighbors, and incident links within bounds.
func (s *SQLiteStore) DirectView(ctx context.Context, focus contextmap.NodeID, opts ViewOptions) (ViewResult, bool, error) {
	return s.queryView(ctx, focus, opts, false)
}

// ExpandedView returns nodes and links reachable from focus within depth, node, and link bounds.
func (s *SQLiteStore) ExpandedView(ctx context.Context, focus contextmap.NodeID, opts ViewOptions) (ViewResult, bool, error) {
	return s.queryView(ctx, focus, opts, true)
}

func (s *SQLiteStore) queryView(
	ctx context.Context,
	focus contextmap.NodeID,
	opts ViewOptions,
	expand bool,
) (ViewResult, bool, error) {
	focusURI, err := focus.URI()
	if err != nil {
		return ViewResult{}, false, fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	opts, err = normalizeViewOptions(opts, expand)
	if err != nil {
		return ViewResult{}, false, err
	}

	var result ViewResult
	var found bool
	err = s.withReadTx(ctx, func(tx *sql.Tx) error {
		startNode, ok, loadErr := loadNodeByURI(ctx, tx, focusURI)
		if loadErr != nil || !ok {
			return loadErr
		}
		found = true
		var bfsErr error
		result, bfsErr = traverseViewTx(ctx, tx, focusURI, startNode, opts)
		return bfsErr
	})
	return result, found, err
}

func traverseViewTx(
	ctx context.Context,
	tx *sql.Tx,
	focusURI string,
	startNode contextmap.Node,
	opts ViewOptions,
) (ViewResult, error) {
	result := ViewResult{
		View: contextmap.View{
			Focus: startNode.ID,
			Nodes: []contextmap.Node{startNode},
		},
	}
	seenNodes := map[string]bool{focusURI: true}
	seenLinks := make(map[int64]bool)
	frontier := []string{focusURI}

	for depth := 0; depth < opts.MaxDepth && len(frontier) > 0; depth++ {
		next, err := expandFrontierTx(ctx, tx, frontier, opts, seenNodes, seenLinks, &result)
		if err != nil {
			return ViewResult{}, err
		}
		frontier = next
	}

	if !result.Truncated && len(frontier) > 0 {
		more, err := hasUnseenIncidentLinksTx(ctx, tx, frontier, opts.LinkKinds, seenLinks)
		if err != nil {
			return ViewResult{}, err
		}
		result.Truncated = more
	}
	return result, nil
}

func expandFrontierTx(
	ctx context.Context,
	tx *sql.Tx,
	frontier []string,
	opts ViewOptions,
	seenNodes map[string]bool,
	seenLinks map[int64]bool,
	result *ViewResult,
) ([]string, error) {
	var nextFrontier []string
	for _, currentURI := range frontier {
		edges, err := loadIncidentEdgesTx(ctx, tx, currentURI, opts.LinkKinds)
		if err != nil {
			return nil, err
		}
		for _, edge := range edges {
			if seenLinks[edge.rowID] {
				continue
			}
			neighborURI, neighborNode := otherEndpoint(currentURI, edge)
			if !seenNodes[neighborURI] {
				if len(result.Nodes) >= opts.MaxNodes {
					result.Truncated = true
					continue
				}
				seenNodes[neighborURI] = true
				result.Nodes = append(result.Nodes, neighborNode)
				nextFrontier = append(nextFrontier, neighborURI)
			}
			if !seenNodes[edge.fromURI] || !seenNodes[edge.toURI] {
				continue
			}
			if len(result.Links) >= opts.MaxLinks {
				result.Truncated = true
				continue
			}
			seenLinks[edge.rowID] = true
			result.Links = append(result.Links, edge.record.Link)
		}
	}
	return nextFrontier, nil
}

func otherEndpoint(currentURI string, edge incidentEdge) (string, contextmap.Node) {
	if edge.fromURI == currentURI {
		return edge.toURI, edge.record.To
	}
	return edge.fromURI, edge.record.From
}

func loadIncidentEdgesTx(
	ctx context.Context,
	tx *sql.Tx,
	uri string,
	kinds []contextmap.LinkKind,
) ([]incidentEdge, error) {
	query, args := buildIncidentQuery(uri, kinds)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query incident edges: %w", ErrStorage)
	}
	defer func() { _ = rows.Close() }()

	var edges []incidentEdge
	for rows.Next() {
		edge, scanErr := scanIncidentEdge(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		edges = append(edges, edge)
	}
	if rows.Err() != nil {
		return nil, fmt.Errorf("iterate incident edges: %w", ErrStorage)
	}
	return edges, nil
}

func hasUnseenIncidentLinksTx(
	ctx context.Context,
	tx *sql.Tx,
	frontier []string,
	kinds []contextmap.LinkKind,
	seenLinks map[int64]bool,
) (bool, error) {
	for _, uri := range frontier {
		edges, err := loadIncidentEdgesTx(ctx, tx, uri, kinds)
		if err != nil {
			return false, err
		}
		for _, edge := range edges {
			if !seenLinks[edge.rowID] {
				return true, nil
			}
		}
	}
	return false, nil
}

func buildIncidentQuery(uri string, kinds []contextmap.LinkKind) (string, []any) {
	query := `
SELECT l.id, l.from_uri, l.to_uri,
       l.kind, l.byte_start, l.byte_end, l.start_line, l.start_col, l.end_line, l.end_col, l.excerpt,
       fn.kind, fn.repository, fn.path, fn.line_start, fn.line_end, fn.concept, fn.ref, fn.label,
       tn.kind, tn.repository, tn.path, tn.line_start, tn.line_end, tn.concept, tn.ref, tn.label
FROM context_links l
JOIN context_nodes fn ON fn.uri = l.from_uri
JOIN context_nodes tn ON tn.uri = l.to_uri
WHERE (l.from_uri = ? OR l.to_uri = ?)`
	args := []any{uri, uri}
	if len(kinds) > 0 {
		placeholders := make([]string, len(kinds))
		for i, kind := range kinds {
			placeholders[i] = "?"
			args = append(args, string(kind))
		}
		query += " AND l.kind IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " ORDER BY l.id ASC"
	return query, args
}

func scanIncidentEdge(rows *sql.Rows) (incidentEdge, error) {
	var edge incidentEdge
	var linkKind, fromKind, toKind string
	err := rows.Scan(
		&edge.rowID, &edge.fromURI, &edge.toURI,
		&linkKind,
		&edge.record.Link.Occurrence.ByteStart, &edge.record.Link.Occurrence.ByteEnd,
		&edge.record.Link.Occurrence.StartLine, &edge.record.Link.Occurrence.StartColumn,
		&edge.record.Link.Occurrence.EndLine, &edge.record.Link.Occurrence.EndColumn,
		&edge.record.Link.Occurrence.Excerpt,
		&fromKind, &edge.record.From.ID.Repository, &edge.record.From.ID.Path,
		&edge.record.From.ID.Lines.Start, &edge.record.From.ID.Lines.End,
		&edge.record.From.ID.Concept, &edge.record.From.ID.Ref, &edge.record.From.Label,
		&toKind, &edge.record.To.ID.Repository, &edge.record.To.ID.Path,
		&edge.record.To.ID.Lines.Start, &edge.record.To.ID.Lines.End,
		&edge.record.To.ID.Concept, &edge.record.To.ID.Ref, &edge.record.To.Label,
	)
	if err != nil {
		return incidentEdge{}, fmt.Errorf("scan incident edge: %w", ErrStorage)
	}
	edge.record.Link.Kind = contextmap.LinkKind(linkKind)
	edge.record.From.ID.Kind = contextmap.NodeKind(fromKind)
	edge.record.To.ID.Kind = contextmap.NodeKind(toKind)
	edge.record.Link.From = edge.record.From.ID
	edge.record.Link.To = edge.record.To.ID
	return edge, nil
}
