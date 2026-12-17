package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AddAllowlistEntry pre-approves an immutable external identity (providerID, subject)
// for automatic account provisioning on login. Role defaults to RoleMember.
func (s *Store) AddAllowlistEntry(ctx context.Context, in AddAllowlistInput) (AllowlistEntry, error) {
	if !ValidProviderID(in.ProviderID) {
		return AllowlistEntry{}, fmt.Errorf("%w: invalid provider_id", ErrInvalid)
	}
	if !validOpaqueText(in.Subject, maxSubjectLen) {
		return AllowlistEntry{}, fmt.Errorf("%w: invalid external subject", ErrInvalid)
	}
	if in.Issuer != "" && !validOpaqueText(in.Issuer, maxMetadataLen) {
		return AllowlistEntry{}, fmt.Errorf("%w: invalid issuer", ErrInvalid)
	}
	if in.CreatedBy != "" && !ValidUserID(in.CreatedBy) {
		return AllowlistEntry{}, fmt.Errorf("%w: invalid created_by user_id", ErrInvalid)
	}
	role := in.Role
	if role == "" {
		role = RoleMember
	}
	if !role.Valid() {
		return AllowlistEntry{}, fmt.Errorf("%w: invalid allowlist role", ErrInvalid)
	}

	id := randomID("alw_")
	note := clampMetadata(in.Note)
	now := s.nowUnixNano()

	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		if _, exists, err := findAllowlistTx(ctx, tx, in.ProviderID, in.Subject); err != nil {
			return err
		} else if exists {
			return ErrConflict
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO allowlist (id, provider_id, subject, issuer, role, note, created_by, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.ProviderID, in.Subject, in.Issuer, string(role), note, in.CreatedBy, now,
		); err != nil {
			return fmt.Errorf("%w: insert allowlist entry: %w", ErrStorage, err)
		}
		return nil
	})
	if err != nil {
		return AllowlistEntry{}, err
	}

	return AllowlistEntry{
		ID:         id,
		ProviderID: in.ProviderID,
		Subject:    in.Subject,
		Issuer:     in.Issuer,
		Role:       role,
		Note:       note,
		CreatedBy:  in.CreatedBy,
		CreatedAt:  timeFromUnixNano(now),
	}, nil
}

// ListAllowlist returns all configured allowlist entries ordered by creation time.
func (s *Store) ListAllowlist(ctx context.Context) ([]AllowlistEntry, error) {
	var out []AllowlistEntry
	err := s.readTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(
			ctx,
			`SELECT id, provider_id, subject, issuer, role, note, created_by, created_at
			 FROM allowlist
			 ORDER BY created_at ASC, id ASC`,
		)
		if err != nil {
			return fmt.Errorf("%w: list allowlist: %w", ErrStorage, err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			entry, err := scanAllowlistEntry(rows)
			if err != nil {
				return err
			}
			out = append(out, entry)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("%w: iterate allowlist: %w", ErrStorage, err)
		}
		return nil
	})
	return out, err
}

// RemoveAllowlistEntry deletes an allowlist entry by its ID.
// Removing an allowlist entry does not affect already-provisioned user accounts.
func (s *Store) RemoveAllowlistEntry(ctx context.Context, entryID string) error {
	if !validOpaqueText(entryID, maxUserIDLen) {
		return fmt.Errorf("%w: invalid allowlist entry id", ErrInvalid)
	}

	return s.writeTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM allowlist WHERE id = ?", entryID)
		if err != nil {
			return fmt.Errorf("%w: delete allowlist entry: %w", ErrStorage, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("%w: allowlist rows affected: %w", ErrStorage, err)
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func findAllowlistTx(ctx context.Context, tx *sql.Tx, providerID, subject string) (AllowlistEntry, bool, error) {
	row := tx.QueryRowContext(
		ctx,
		`SELECT id, provider_id, subject, issuer, role, note, created_by, created_at
		 FROM allowlist
		 WHERE provider_id = ? AND subject = ?`,
		providerID, subject,
	)
	entry, err := scanAllowlistEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AllowlistEntry{}, false, nil
	}
	if err != nil {
		return AllowlistEntry{}, false, err
	}
	return entry, true, nil
}

func scanAllowlistEntry(row rowScanner) (AllowlistEntry, error) {
	var (
		entry     AllowlistEntry
		role      string
		createdAt int64
	)
	if err := row.Scan(
		&entry.ID, &entry.ProviderID, &entry.Subject, &entry.Issuer,
		&role, &entry.Note, &entry.CreatedBy, &createdAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AllowlistEntry{}, err
		}
		return AllowlistEntry{}, fmt.Errorf("%w: scan allowlist entry: %w", ErrStorage, err)
	}
	entry.Role = Role(role)
	entry.CreatedAt = timeFromUnixNano(createdAt)
	return entry, nil
}
