package users

import (
	"context"
	"database/sql"
	"fmt"
)

const currentSchemaVersion = 2

const schemaV1SQL = `
CREATE TABLE users (
	id TEXT PRIMARY KEY,
	role TEXT NOT NULL CHECK(role IN ('admin', 'member')),
	status TEXT NOT NULL CHECK(status IN ('active', 'disabled')),
	display_name TEXT NOT NULL DEFAULT '',
	login TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE external_identities (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	provider_id TEXT NOT NULL,
	subject TEXT NOT NULL,
	issuer TEXT NOT NULL DEFAULT '',
	display_name TEXT NOT NULL DEFAULT '',
	login TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	linked_at INTEGER NOT NULL,
	last_login_at INTEGER,
	UNIQUE(provider_id, subject)
) STRICT;
CREATE INDEX idx_external_identities_user_id ON external_identities(user_id);

CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash BLOB NOT NULL UNIQUE CHECK(length(token_hash) = 32),
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	revoked_at INTEGER
) STRICT;
CREATE INDEX idx_sessions_user_id ON sessions(user_id);
CREATE INDEX idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE bootstrap_state (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	code_hash BLOB CHECK(code_hash IS NULL OR length(code_hash) = 32),
	disabled INTEGER NOT NULL CHECK(disabled IN (0, 1)),
	created_at INTEGER NOT NULL,
	claimed_at INTEGER,
	claimed_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL
) STRICT;

CREATE TABLE invites (
	id TEXT PRIMARY KEY,
	token_hash BLOB NOT NULL UNIQUE CHECK(length(token_hash) = 32),
	role TEXT NOT NULL CHECK(role IN ('admin', 'member')),
	note TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	used_at INTEGER,
	used_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
	revoked_at INTEGER
) STRICT;
CREATE INDEX idx_invites_expires_at ON invites(expires_at);

CREATE TABLE allowlist (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL,
	subject TEXT NOT NULL,
	issuer TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL CHECK(role IN ('admin', 'member')),
	note TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	UNIQUE(provider_id, subject)
) STRICT;

CREATE TABLE auth_flows (
	state_hash BLOB PRIMARY KEY CHECK(length(state_hash) = 32),
	provider_id TEXT NOT NULL,
	code_verifier TEXT NOT NULL,
	nonce TEXT NOT NULL,
	intent TEXT NOT NULL CHECK(intent IN ('login', 'bootstrap', 'invite', 'link')),
	target_user_id TEXT NOT NULL DEFAULT '',
	secret_hash BLOB CHECK(secret_hash IS NULL OR length(secret_hash) = 32),
	redirect_uri TEXT NOT NULL DEFAULT '',
	redirect_target TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX idx_auth_flows_expires_at ON auth_flows(expires_at);

PRAGMA user_version = 1;
`

const schemaV2SQL = `
CREATE TABLE local_credentials (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	username TEXT NOT NULL UNIQUE,
	password_hash BLOB NOT NULL CHECK(length(password_hash) = 32),
	password_salt BLOB NOT NULL CHECK(length(password_salt) = 16),
	password_iter INTEGER NOT NULL CHECK(password_iter >= 10000),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	last_login_at INTEGER
) STRICT;

PRAGMA user_version = 2;
`

func (s *Store) migrate(ctx context.Context) error {
	return s.writeTx(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fmt.Errorf("%w: read schema version: %w", ErrStorage, err)
		}
		switch {
		case version == currentSchemaVersion:
			return nil
		case version > currentSchemaVersion:
			return fmt.Errorf("%w: unsupported schema version %d", ErrStorage, version)
		}
		if version == 0 {
			if _, err := tx.ExecContext(ctx, schemaV1SQL); err != nil {
				return fmt.Errorf("%w: apply schema v1: %w", ErrStorage, err)
			}
			version = 1
		}
		if version == 1 {
			if _, err := tx.ExecContext(ctx, schemaV2SQL); err != nil {
				return fmt.Errorf("%w: apply schema v2: %w", ErrStorage, err)
			}
		}
		return nil
	})
}
