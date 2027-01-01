package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

type encodedTarget struct {
	uri          string
	target       linker.Target
	aliasesJSON  string
	metadataJSON string
	updatedAt    string
}

// UpsertTargets inserts or replaces targets in catalog while enforcing maxTargets.
func (s *Store) UpsertTargets(ctx context.Context, catalog string, targets []linker.Target, maxTargets int) error {
	encoded, err := encodeTargets(targets)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		if err := requireCatalogTx(ctx, tx, catalog); err != nil {
			return err
		}
		for _, item := range encoded {
			if err := upsertTargetTx(ctx, tx, catalog, item); err != nil {
				return err
			}
		}
		if err := enforceCatalogLimitTx(ctx, tx, catalog, maxTargets); err != nil {
			return err
		}
		return touchCatalogTx(ctx, tx, catalog, now)
	})
}

// DeleteTargets removes targets with the given IDs from catalog.
func (s *Store) DeleteTargets(ctx context.Context, catalog string, ids []contextmap.NodeID) error {
	uris := make([]string, len(ids))
	for i, id := range ids {
		uri, err := id.URI()
		if err != nil {
			return fmt.Errorf("target ID %d: %w: %w", i, err, linker.ErrInvalid)
		}
		uris[i] = uri
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		if err := requireCatalogTx(ctx, tx, catalog); err != nil {
			return err
		}
		for _, uri := range uris {
			if _, err := tx.ExecContext(ctx, `DELETE FROM linker_targets WHERE catalog_name = ? AND uri = ?`, catalog, uri); err != nil {
				return fmt.Errorf("delete target: %w", linker.ErrStorage)
			}
		}
		return touchCatalogTx(ctx, tx, catalog, now)
	})
}

// ReplaceSourceTargets atomically replaces all targets in catalog owned by source.
func (s *Store) ReplaceSourceTargets(
	ctx context.Context,
	catalog string,
	source string,
	targets []linker.Target,
	maxTargets int,
) error {
	tagged := make([]linker.Target, len(targets))
	for i, target := range targets {
		target.Source = source
		tagged[i] = target
	}
	encoded, err := encodeTargets(tagged)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.execWrite(ctx, func(tx *sql.Tx) error {
		if err := requireCatalogTx(ctx, tx, catalog); err != nil {
			return err
		}
		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM linker_targets WHERE catalog_name = ? AND source = ?`,
			catalog, source,
		); err != nil {
			return fmt.Errorf("clear source targets: %w", linker.ErrStorage)
		}
		for _, item := range encoded {
			if err := upsertTargetTx(ctx, tx, catalog, item); err != nil {
				return err
			}
		}
		if err := enforceCatalogLimitTx(ctx, tx, catalog, maxTargets); err != nil {
			return err
		}
		return touchCatalogTx(ctx, tx, catalog, now)
	})
}

// ListTargets loads targets matching filter across catalogs, deduplicated and ordered by URI.
func (s *Store) ListTargets(ctx context.Context, catalogs []string, filter linker.TargetFilter) ([]linker.Target, error) {
	if len(catalogs) == 0 {
		return nil, fmt.Errorf("catalogs required: %w", linker.ErrInvalid)
	}
	var out []linker.Target
	err := s.execRead(ctx, func(tx *sql.Tx) error {
		for _, name := range catalogs {
			if err := requireCatalogTx(ctx, tx, name); err != nil {
				return fmt.Errorf("catalog %q: %w", name, err)
			}
		}
		query, args := buildListTargetsQuery(catalogs, filter)
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("list targets: %w", linker.ErrStorage)
		}
		defer func() { _ = rows.Close() }()

		seen := make(map[string]bool)
		for rows.Next() {
			uri, target, scanErr := scanTargetRow(rows)
			if scanErr != nil {
				return scanErr
			}
			if seen[uri] || !matchesRepoScope(target, filter.Repositories) {
				continue
			}
			seen[uri] = true
			out = append(out, target)
		}
		if rows.Err() != nil {
			return fmt.Errorf("iterate targets: %w", linker.ErrStorage)
		}
		return nil
	})
	return out, err
}

func buildListTargetsQuery(catalogs []string, filter linker.TargetFilter) (string, []any) {
	query := `
SELECT uri, kind, repository_key, path, line_start, line_end, concept, ref,
       title, aliases_json, web_url, connection, forge, repository, checkout, source,
       metadata_json, updated_at
FROM linker_targets
WHERE catalog_name IN (` + joinPlaceholders(len(catalogs)) + `)`
	args := make([]any, 0, len(catalogs)+len(filter.Kinds)+len(filter.Connections)+1)
	for _, name := range catalogs {
		args = append(args, name)
	}
	if filter.Source != "" {
		query += ` AND source = ?`
		args = append(args, filter.Source)
	}
	if len(filter.Kinds) > 0 {
		query += ` AND kind IN (` + joinPlaceholders(len(filter.Kinds)) + `)`
		for _, kind := range filter.Kinds {
			args = append(args, string(kind))
		}
	}
	if len(filter.Connections) > 0 {
		query += ` AND connection IN (` + joinPlaceholders(len(filter.Connections)) + `)`
		for _, conn := range filter.Connections {
			args = append(args, conn)
		}
	}
	query += ` ORDER BY uri ASC, catalog_name ASC`
	return query, args
}

func scanTargetRow(rows *sql.Rows) (string, linker.Target, error) {
	var uri, kind, aliasesJSON, metadataJSON, updated string
	var target linker.Target
	err := rows.Scan(
		&uri, &kind, &target.ID.Repository, &target.ID.Path,
		&target.ID.Lines.Start, &target.ID.Lines.End,
		&target.ID.Concept, &target.ID.Ref,
		&target.Title, &aliasesJSON, &target.WebURL,
		&target.Connection, &target.Forge, &target.Repository,
		&target.Checkout, &target.Source, &metadataJSON, &updated,
	)
	if err != nil {
		return "", linker.Target{}, fmt.Errorf("scan target: %w", linker.ErrStorage)
	}
	target.ID.Kind = contextmap.NodeKind(kind)
	if aliasesJSON != "" && aliasesJSON != "[]" {
		if err := json.Unmarshal([]byte(aliasesJSON), &target.Aliases); err != nil {
			return "", linker.Target{}, fmt.Errorf("decode target aliases: %w", linker.ErrStorage)
		}
	}
	if metadataJSON != "" && metadataJSON != "{}" {
		if err := json.Unmarshal([]byte(metadataJSON), &target.Metadata); err != nil {
			return "", linker.Target{}, fmt.Errorf("decode target metadata: %w", linker.ErrStorage)
		}
	}
	target.UpdatedAt = parseTimestamp(updated)
	return uri, target, nil
}

func encodeTargets(targets []linker.Target) ([]encodedTarget, error) {
	now := time.Now().UTC()
	out := make([]encodedTarget, len(targets))
	for i, target := range targets {
		uri, err := target.ID.URI()
		if err != nil {
			return nil, fmt.Errorf("target %d: %w: %w", i, err, linker.ErrInvalid)
		}
		aliases := target.Aliases
		if aliases == nil {
			aliases = []string{}
		}
		aliasesBytes, err := json.Marshal(aliases)
		if err != nil {
			return nil, fmt.Errorf("encode target aliases: %w", linker.ErrInvalid)
		}
		meta := target.Metadata
		if meta == nil {
			meta = map[string]string{}
		}
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			return nil, fmt.Errorf("encode target metadata: %w", linker.ErrInvalid)
		}
		ts := target.UpdatedAt
		if ts.IsZero() {
			ts = now
		}
		out[i] = encodedTarget{
			uri:          uri,
			target:       target,
			aliasesJSON:  string(aliasesBytes),
			metadataJSON: string(metaBytes),
			updatedAt:    ts.UTC().Format(time.RFC3339Nano),
		}
	}
	return out, nil
}

func requireCatalogTx(ctx context.Context, tx *sql.Tx, catalog string) error {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT name FROM linker_catalogs WHERE name = ?`, catalog).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return linker.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check catalog: %w", linker.ErrStorage)
	}
	return nil
}

func upsertTargetTx(ctx context.Context, tx *sql.Tx, catalog string, item encodedTarget) error {
	t := item.target
	_, err := tx.ExecContext(ctx, `
INSERT INTO linker_targets (
	catalog_name, uri, kind, repository_key, path, line_start, line_end, concept, ref,
	title, aliases_json, web_url, connection, forge, repository, checkout, source,
	metadata_json, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(catalog_name, uri) DO UPDATE SET
	kind = excluded.kind,
	repository_key = excluded.repository_key,
	path = excluded.path,
	line_start = excluded.line_start,
	line_end = excluded.line_end,
	concept = excluded.concept,
	ref = excluded.ref,
	title = excluded.title,
	aliases_json = excluded.aliases_json,
	web_url = excluded.web_url,
	connection = excluded.connection,
	forge = excluded.forge,
	repository = excluded.repository,
	checkout = excluded.checkout,
	source = excluded.source,
	metadata_json = excluded.metadata_json,
	updated_at = excluded.updated_at`,
		catalog, item.uri, string(t.ID.Kind), t.ID.Repository, t.ID.Path,
		t.ID.Lines.Start, t.ID.Lines.End, t.ID.Concept, t.ID.Ref,
		t.Title, item.aliasesJSON, t.WebURL, t.Connection, t.Forge,
		t.Repository, t.Checkout, t.Source, item.metadataJSON, item.updatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert target: %w", linker.ErrStorage)
	}
	return nil
}

func enforceCatalogLimitTx(ctx context.Context, tx *sql.Tx, catalog string, maxTargets int) error {
	if maxTargets <= 0 {
		return nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM linker_targets WHERE catalog_name = ?`, catalog).Scan(&count); err != nil {
		return fmt.Errorf("count catalog targets: %w", linker.ErrStorage)
	}
	if count > maxTargets {
		return linker.ErrCatalogFull
	}
	return nil
}

func touchCatalogTx(ctx context.Context, tx *sql.Tx, catalog, updatedAt string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE linker_catalogs SET updated_at = ? WHERE name = ?`, updatedAt, catalog); err != nil {
		return fmt.Errorf("update catalog timestamp: %w", linker.ErrStorage)
	}
	return nil
}

func matchesRepoScope(target linker.Target, repos []string) bool {
	if len(repos) == 0 {
		return true
	}
	return slices.ContainsFunc(repos, func(repo string) bool {
		if target.Repository != "" && strings.EqualFold(target.Repository, repo) {
			return true
		}
		if strings.EqualFold(target.ID.Repository, repo) {
			return true
		}
		return strings.HasSuffix(strings.ToLower(target.ID.Repository), "/"+strings.ToLower(repo))
	})
}
