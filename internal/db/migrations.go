package db

import (
	"context"
	"fmt"
)

const schemaV1 = `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS admin_sessions (
	token_hash TEXT PRIMARY KEY,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	status TEXT NOT NULL DEFAULT 'active',
	last_seen_at INTEGER,
	last_addr TEXT NOT NULL DEFAULT '',
	app_version TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS pairing_tokens (
	id TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL UNIQUE,
	label TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL,
	used_at INTEGER,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS folders (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE,
	paused INTEGER NOT NULL DEFAULT 0,
	ignore_patterns TEXT NOT NULL DEFAULT '',
	current_seq INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS device_folders (
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	mode TEXT NOT NULL DEFAULT 'send_receive',
	paused INTEGER NOT NULL DEFAULT 0,
	last_synced_seq INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (device_id, folder_id)
);

CREATE TABLE IF NOT EXISTS file_entries (
	folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	rel_path TEXT NOT NULL,
	size INTEGER NOT NULL,
	mtime_ns INTEGER NOT NULL,
	sha256 TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	seq INTEGER NOT NULL,
	updated_by_device TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (folder_id, rel_path)
);

CREATE INDEX IF NOT EXISTS idx_file_entries_folder_seq ON file_entries(folder_id, seq);

CREATE TABLE IF NOT EXISTS device_file_status (
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	rel_path TEXT NOT NULL,
	state TEXT NOT NULL,
	error_message TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (device_id, folder_id, rel_path)
);

CREATE INDEX IF NOT EXISTS idx_device_file_status_folder ON device_file_status(folder_id, state);

CREATE TABLE IF NOT EXISTS server_folder_issues (
	folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	rel_path TEXT NOT NULL,
	state TEXT NOT NULL,
	error_message TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (folder_id, rel_path)
);

CREATE TABLE IF NOT EXISTS events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp INTEGER NOT NULL,
	level TEXT NOT NULL,
	device_id TEXT NOT NULL DEFAULT '',
	folder_id TEXT NOT NULL DEFAULT '',
	rel_path TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_events_timestamp ON events(timestamp DESC);
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaV1); err != nil {
		return fmt.Errorf("apply schema v1: %w", err)
	}
	return nil
}
