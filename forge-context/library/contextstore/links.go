package contextstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

type preparedLink struct {
	link    contextmap.Link
	fromURI string
	toURI   string
}

// ReplaceOutgoingLinks atomically replaces outgoing links from source (filtered by kind
// when non-empty) and upserts source and destination nodes inside one transaction.
func (s *SQLiteStore) ReplaceOutgoingLinks(
	ctx context.Context,
	source contextmap.Node,
	kind contextmap.LinkKind,
	targets []contextmap.Node,
	links []contextmap.Link,
) error {
	sourceURI, err := source.ID.URI()
	if err != nil {
		return fmt.Errorf("source node: %w: %w", err, ErrInvalid)
	}

	targetURIs, err := validateNodes(targets)
	if err != nil {
		return err
	}
	prepared, err := prepareOutgoingLinks(source.ID, sourceURI, kind, links)
	if err != nil {
		return err
	}

	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if err := upsertNodeTx(ctx, tx, sourceURI, source, true); err != nil {
			return err
		}
		seenTargets := make(map[string]bool, len(targets)+1)
		seenTargets[sourceURI] = true
		for i, target := range targets {
			if err := upsertNodeTx(ctx, tx, targetURIs[i], target, true); err != nil {
				return err
			}
			seenTargets[targetURIs[i]] = true
		}
		if err := deleteOutgoingLinksTx(ctx, tx, sourceURI, kind); err != nil {
			return err
		}
		for _, item := range prepared {
			if !seenTargets[item.toURI] {
				if err := upsertNodeTx(ctx, tx, item.toURI, contextmap.Node{ID: item.link.To}, true); err != nil {
					return err
				}
				seenTargets[item.toURI] = true
			}
			if err := insertLinkTx(ctx, tx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

func validateNodes(nodes []contextmap.Node) ([]string, error) {
	uris := make([]string, len(nodes))
	for i, node := range nodes {
		uri, err := node.ID.URI()
		if err != nil {
			return nil, fmt.Errorf("target node %d: %w: %w", i, err, ErrInvalid)
		}
		uris[i] = uri
	}
	return uris, nil
}

func prepareOutgoingLinks(
	sourceID contextmap.NodeID,
	sourceURI string,
	kind contextmap.LinkKind,
	links []contextmap.Link,
) ([]preparedLink, error) {
	prepared := make([]preparedLink, len(links))
	for i, link := range links {
		if err := link.Validate(); err != nil {
			return nil, fmt.Errorf("link %d: %w: %w", i, err, ErrInvalid)
		}
		if link.From != sourceID {
			return nil, fmt.Errorf("link %d source does not match replaced source: %w", i, ErrInvalid)
		}
		if kind != "" && link.Kind != kind {
			return nil, fmt.Errorf("link %d kind %q does not match %q: %w", i, link.Kind, kind, ErrInvalid)
		}
		toURI, err := link.To.URI()
		if err != nil {
			return nil, fmt.Errorf("link %d destination: %w: %w", i, err, ErrInvalid)
		}
		prepared[i] = preparedLink{link: link, fromURI: sourceURI, toURI: toURI}
	}
	return prepared, nil
}

// ForwardLinks returns outgoing links from the given node.
func (s *SQLiteStore) ForwardLinks(ctx context.Context, from contextmap.NodeID, opts LinkQuery) ([]LinkRecord, error) {
	return s.queryDirectedLinks(ctx, from, opts, true)
}

// Backlinks returns incoming links pointing to the given node, including mention excerpts.
func (s *SQLiteStore) Backlinks(ctx context.Context, to contextmap.NodeID, opts LinkQuery) ([]LinkRecord, error) {
	return s.queryDirectedLinks(ctx, to, opts, false)
}

func (s *SQLiteStore) queryDirectedLinks(
	ctx context.Context,
	endpoint contextmap.NodeID,
	opts LinkQuery,
	forward bool,
) ([]LinkRecord, error) {
	uri, err := endpoint.URI()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	opts, err = normalizeLinkQuery(opts)
	if err != nil {
		return nil, err
	}

	var records []LinkRecord
	err = s.withReadTx(ctx, func(tx *sql.Tx) error {
		query, args := buildDirectedLinkQuery(uri, opts, forward)
		rows, queryErr := tx.QueryContext(ctx, query, args...)
		if queryErr != nil {
			return fmt.Errorf("query links: %w", ErrStorage)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			rec, scanErr := scanLinkRecord(rows)
			if scanErr != nil {
				return scanErr
			}
			records = append(records, rec)
		}
		if rows.Err() != nil {
			return fmt.Errorf("iterate links: %w", ErrStorage)
		}
		return nil
	})
	return records, err
}

func buildDirectedLinkQuery(uri string, opts LinkQuery, forward bool) (string, []any) {
	column := "l.to_uri"
	if forward {
		column = "l.from_uri"
	}
	query := `
SELECT l.kind, l.byte_start, l.byte_end, l.start_line, l.start_col, l.end_line, l.end_col, l.excerpt,
       fn.kind, fn.repository, fn.path, fn.line_start, fn.line_end, fn.concept, fn.ref, fn.label,
       tn.kind, tn.repository, tn.path, tn.line_start, tn.line_end, tn.concept, tn.ref, tn.label
FROM context_links l
JOIN context_nodes fn ON fn.uri = l.from_uri
JOIN context_nodes tn ON tn.uri = l.to_uri
WHERE ` + column + ` = ?`
	args := []any{uri}
	if opts.Kind != "" {
		query += " AND l.kind = ?"
		args = append(args, string(opts.Kind))
	}
	query += " ORDER BY l.id ASC LIMIT ? OFFSET ?"
	args = append(args, opts.Limit, opts.Offset)
	return query, args
}

func scanLinkRecord(rows *sql.Rows) (LinkRecord, error) {
	var rec LinkRecord
	var linkKind, fromKind, toKind string
	err := rows.Scan(
		&linkKind,
		&rec.Link.Occurrence.ByteStart, &rec.Link.Occurrence.ByteEnd,
		&rec.Link.Occurrence.StartLine, &rec.Link.Occurrence.StartColumn,
		&rec.Link.Occurrence.EndLine, &rec.Link.Occurrence.EndColumn,
		&rec.Link.Occurrence.Excerpt,
		&fromKind, &rec.From.ID.Repository, &rec.From.ID.Path,
		&rec.From.ID.Lines.Start, &rec.From.ID.Lines.End,
		&rec.From.ID.Concept, &rec.From.ID.Ref, &rec.From.Label,
		&toKind, &rec.To.ID.Repository, &rec.To.ID.Path,
		&rec.To.ID.Lines.Start, &rec.To.ID.Lines.End,
		&rec.To.ID.Concept, &rec.To.ID.Ref, &rec.To.Label,
	)
	if err != nil {
		return LinkRecord{}, fmt.Errorf("scan link record: %w", ErrStorage)
	}
	rec.Link.Kind = contextmap.LinkKind(linkKind)
	rec.From.ID.Kind = contextmap.NodeKind(fromKind)
	rec.To.ID.Kind = contextmap.NodeKind(toKind)
	rec.Link.From = rec.From.ID
	rec.Link.To = rec.To.ID
	return rec, nil
}

func deleteOutgoingLinksTx(ctx context.Context, tx *sql.Tx, fromURI string, kind contextmap.LinkKind) error {
	var err error
	if kind == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM context_links WHERE from_uri = ?", fromURI)
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM context_links WHERE from_uri = ? AND kind = ?", fromURI, string(kind))
	}
	if err != nil {
		return fmt.Errorf("delete outgoing links: %w", ErrStorage)
	}
	return nil
}

func insertLinkTx(ctx context.Context, tx *sql.Tx, item preparedLink) error {
	occ := item.link.Occurrence
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO context_links
			(kind, from_uri, to_uri, byte_start, byte_end, start_line, start_col, end_line, end_col, excerpt)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(item.link.Kind), item.fromURI, item.toURI,
		occ.ByteStart, occ.ByteEnd, occ.StartLine, occ.StartColumn, occ.EndLine, occ.EndColumn, occ.Excerpt,
	)
	if err != nil {
		return fmt.Errorf("insert link: %w", ErrStorage)
	}
	return nil
}
