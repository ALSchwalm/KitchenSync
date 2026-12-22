package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

func (s *Store) CreateFolder(ctx context.Context, label, path, ignorePatterns string) (Folder, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return Folder{}, fmt.Errorf("resolve folder path: %w", err)
	}
	now := time.Now().UTC()
	f := Folder{
		ID:             uuid.NewString(),
		Label:          label,
		Path:           absPath,
		Paused:         false,
		IgnorePatterns: ignorePatterns,
		CurrentSeq:     0,
		CreatedAt:      now,
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO folders (id, label, path, paused, ignore_patterns, current_seq, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Label, f.Path, boolToInt(f.Paused), f.IgnorePatterns, f.CurrentSeq, f.CreatedAt.Unix(),
	)
	if err != nil {
		return Folder{}, fmt.Errorf("insert folder: %w", err)
	}
	return f, nil
}

func (s *Store) GetFolder(ctx context.Context, id string) (Folder, error) {
	return s.scanFolder(s.db.QueryRowContext(ctx,
		`SELECT id, label, path, paused, ignore_patterns, current_seq, created_at FROM folders WHERE id = ?`, id))
}

func (s *Store) ListFolders(ctx context.Context) ([]Folder, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, label, path, paused, ignore_patterns, current_seq, created_at FROM folders ORDER BY label ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Folder
	for rows.Next() {
		f, err := s.scanFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) UpdateFolder(ctx context.Context, id, label, ignorePatterns string, paused bool) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE folders SET label = ?, ignore_patterns = ?, paused = ? WHERE id = ?`,
		label, ignorePatterns, boolToInt(paused), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteFolder(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetDeviceFolder(ctx context.Context, deviceID, folderID, mode string, paused bool) error {
	if !ValidFolderMode(mode) {
		return fmt.Errorf("invalid folder mode: %q", mode)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO device_folders (device_id, folder_id, mode, paused, last_synced_seq)
		 VALUES (?, ?, ?, ?, -1)
		 ON CONFLICT(device_id, folder_id) DO UPDATE SET mode = excluded.mode, paused = excluded.paused`,
		deviceID, folderID, mode, boolToInt(paused),
	)
	return err
}

func (s *Store) RemoveDeviceFolder(ctx context.Context, deviceID, folderID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM device_folders WHERE device_id = ? AND folder_id = ?`, deviceID, folderID)
	return err
}

func (s *Store) GetDeviceFolder(ctx context.Context, deviceID, folderID string) (DeviceFolderView, error) {
	var v DeviceFolderView
	var paused int
	err := s.db.QueryRowContext(ctx, `
		SELECT df.device_id, df.folder_id, df.mode, df.paused, df.last_synced_seq,
		       d.name, f.label, f.path, f.current_seq
		FROM device_folders df
		JOIN devices d ON d.id = df.device_id
		JOIN folders f ON f.id = df.folder_id
		WHERE df.device_id = ? AND df.folder_id = ?`,
		deviceID, folderID,
	).Scan(&v.DeviceID, &v.FolderID, &v.Mode, &paused, &v.LastSyncedSeq,
		&v.DeviceName, &v.FolderLabel, &v.FolderPath, &v.CurrentSeq)
	if err == sql.ErrNoRows {
		return DeviceFolderView{}, ErrNotFound
	}
	if err != nil {
		return DeviceFolderView{}, err
	}
	v.Paused = paused != 0
	return v, nil
}

func (s *Store) ListFoldersForDevice(ctx context.Context, deviceID string) ([]DeviceFolderView, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT df.device_id, df.folder_id, df.mode, df.paused, df.last_synced_seq,
		       d.name, f.label, f.path, f.current_seq
		FROM device_folders df
		JOIN devices d ON d.id = df.device_id
		JOIN folders f ON f.id = df.folder_id
		WHERE df.device_id = ?
		ORDER BY f.label ASC`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceFolderView
	for rows.Next() {
		var v DeviceFolderView
		var paused int
		if err := rows.Scan(&v.DeviceID, &v.FolderID, &v.Mode, &paused, &v.LastSyncedSeq,
			&v.DeviceName, &v.FolderLabel, &v.FolderPath, &v.CurrentSeq); err != nil {
			return nil, err
		}
		v.Paused = paused != 0
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ListDevicesForFolder(ctx context.Context, folderID string) ([]DeviceFolderView, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT df.device_id, df.folder_id, df.mode, df.paused, df.last_synced_seq,
		       d.name, f.label, f.path, f.current_seq
		FROM device_folders df
		JOIN devices d ON d.id = df.device_id
		JOIN folders f ON f.id = df.folder_id
		WHERE df.folder_id = ?
		ORDER BY d.name ASC`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceFolderView
	for rows.Next() {
		var v DeviceFolderView
		var paused int
		if err := rows.Scan(&v.DeviceID, &v.FolderID, &v.Mode, &paused, &v.LastSyncedSeq,
			&v.DeviceName, &v.FolderLabel, &v.FolderPath, &v.CurrentSeq); err != nil {
			return nil, err
		}
		v.Paused = paused != 0
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDeviceFolderSyncedSeq(ctx context.Context, deviceID, folderID string, seq int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE device_folders SET last_synced_seq = ? WHERE device_id = ? AND folder_id = ?`,
		seq, deviceID, folderID)
	return err
}

func (s *Store) GetFolderStats(ctx context.Context, folderID string) (FolderStats, error) {
	var st FolderStats
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM file_entries WHERE folder_id = ? AND deleted = 0`,
		folderID).Scan(&st.FileCount, &st.TotalBytes)
	if err != nil {
		return FolderStats{}, err
	}
	var devIssues, srvIssues int64
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM device_file_status WHERE folder_id = ? AND state != 'synced'`,
		folderID).Scan(&devIssues)
	if err != nil {
		return FolderStats{}, err
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM server_folder_issues WHERE folder_id = ?`,
		folderID).Scan(&srvIssues)
	if err != nil {
		return FolderStats{}, err
	}
	st.IssueCount = devIssues + srvIssues
	return st, nil
}

func (s *Store) scanFolder(row scanner) (Folder, error) {
	var f Folder
	var paused int
	var createdAt int64
	err := row.Scan(&f.ID, &f.Label, &f.Path, &paused, &f.IgnorePatterns, &f.CurrentSeq, &createdAt)
	if err == sql.ErrNoRows {
		return Folder{}, ErrNotFound
	}
	if err != nil {
		return Folder{}, err
	}
	f.Paused = paused != 0
	f.CreatedAt = time.Unix(createdAt, 0).UTC()
	return f, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
