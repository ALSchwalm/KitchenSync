package db

import (
	"context"
	"database/sql"
	"time"
)

func (s *Store) GetFileEntry(ctx context.Context, folderID, relPath string) (FileEntry, error) {
	return s.scanFileEntry(s.db.QueryRowContext(ctx,
		`SELECT folder_id, rel_path, size, mtime_ns, sha256, deleted, seq, updated_by_device, updated_at
		 FROM file_entries WHERE folder_id = ? AND rel_path = ?`, folderID, relPath))
}

func (s *Store) ListFileEntries(ctx context.Context, folderID string, sinceSeq int64) ([]FileEntry, int64, error) {
	var currentSeq int64
	err := s.db.QueryRowContext(ctx, `SELECT current_seq FROM folders WHERE id = ?`, folderID).Scan(&currentSeq)
	if err == sql.ErrNoRows {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}

	var rows *sql.Rows
	if sinceSeq > 0 {
		rows, err = s.db.QueryContext(ctx,
			`SELECT folder_id, rel_path, size, mtime_ns, sha256, deleted, seq, updated_by_device, updated_at
			 FROM file_entries WHERE folder_id = ? AND seq > ? ORDER BY seq ASC`, folderID, sinceSeq)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT folder_id, rel_path, size, mtime_ns, sha256, deleted, seq, updated_by_device, updated_at
			 FROM file_entries WHERE folder_id = ? ORDER BY rel_path ASC`, folderID)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []FileEntry
	for rows.Next() {
		fe, err := s.scanFileEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, fe)
	}
	return out, currentSeq, rows.Err()
}

// UpsertFileEntry increments the folder's monotonic sequence number and updates the file entry atomically.
func (s *Store) UpsertFileEntry(ctx context.Context, fe FileEntry) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var nextSeq int64
	err = tx.QueryRowContext(ctx, `SELECT current_seq + 1 FROM folders WHERE id = ?`, fe.FolderID).Scan(&nextSeq)
	if err == sql.ErrNoRows {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE folders SET current_seq = ? WHERE id = ?`, nextSeq, fe.FolderID); err != nil {
		return 0, err
	}

	now := time.Now().UTC().Unix()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO file_entries (folder_id, rel_path, size, mtime_ns, sha256, deleted, seq, updated_by_device, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(folder_id, rel_path) DO UPDATE SET
			size = excluded.size,
			mtime_ns = excluded.mtime_ns,
			sha256 = excluded.sha256,
			deleted = excluded.deleted,
			seq = excluded.seq,
			updated_by_device = excluded.updated_by_device,
			updated_at = excluded.updated_at`,
		fe.FolderID, fe.RelPath, fe.Size, fe.MtimeNs, fe.SHA256, boolToInt(fe.Deleted), nextSeq, fe.UpdatedByDevice, now,
	)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return nextSeq, nil
}

// ReplaceDeviceFileStatuses replaces all reported non-synced file statuses for a device+folder.
func (s *Store) ReplaceDeviceFileStatuses(ctx context.Context, deviceID, folderID string, statuses []DeviceFileStatus) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM device_file_status WHERE device_id = ? AND folder_id = ?`, deviceID, folderID); err != nil {
		return err
	}

	now := time.Now().UTC().Unix()
	for _, st := range statuses {
		if st.State == "synced" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO device_file_status (device_id, folder_id, rel_path, state, error_message, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			deviceID, folderID, st.RelPath, st.State, st.ErrorMessage, now); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) ReplaceServerFolderIssues(ctx context.Context, folderID string, issues []DeviceFileStatus) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM server_folder_issues WHERE folder_id = ?`, folderID); err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	for _, iss := range issues {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR REPLACE INTO server_folder_issues (folder_id, rel_path, state, error_message, updated_at)
			VALUES (?, ?, ?, ?, ?)`,
			folderID, iss.RelPath, iss.State, iss.ErrorMessage, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListDeviceFileStatuses(ctx context.Context, folderID string) ([]DeviceFileStatus, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT 'server' AS device_id, 'Server' AS device_name, folder_id, rel_path, state, error_message, updated_at
		FROM server_folder_issues
		WHERE folder_id = ?
		UNION ALL
		SELECT dfs.device_id, d.name, dfs.folder_id, dfs.rel_path, dfs.state, dfs.error_message, dfs.updated_at
		FROM device_file_status dfs
		JOIN devices d ON d.id = dfs.device_id
		WHERE dfs.folder_id = ?
		ORDER BY updated_at DESC`, folderID, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceFileStatus
	for rows.Next() {
		var st DeviceFileStatus
		var ts int64
		if err := rows.Scan(&st.DeviceID, &st.DeviceName, &st.FolderID, &st.RelPath, &st.State, &st.ErrorMessage, &ts); err != nil {
			return nil, err
		}
		st.UpdatedAt = time.Unix(ts, 0).UTC()
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) scanFileEntry(row scanner) (FileEntry, error) {
	var fe FileEntry
	var deleted int
	var updatedAt int64
	err := row.Scan(&fe.FolderID, &fe.RelPath, &fe.Size, &fe.MtimeNs, &fe.SHA256, &deleted, &fe.Seq, &fe.UpdatedByDevice, &updatedAt)
	if err == sql.ErrNoRows {
		return FileEntry{}, ErrNotFound
	}
	if err != nil {
		return FileEntry{}, err
	}
	fe.Deleted = deleted != 0
	fe.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return fe, nil
}
