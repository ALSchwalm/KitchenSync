package db

import (
	"context"
	"time"
)

func (s *Store) AddEvent(ctx context.Context, level, deviceID, folderID, relPath, message string) (Event, error) {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO events (timestamp, level, device_id, folder_id, rel_path, message)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		now.Unix(), level, deviceID, folderID, relPath, message)
	if err != nil {
		return Event{}, err
	}
	id, _ := res.LastInsertId()
	return Event{
		ID:        id,
		Timestamp: now,
		Level:     level,
		DeviceID:  deviceID,
		FolderID:  folderID,
		RelPath:   relPath,
		Message:   message,
	}, nil
}

func (s *Store) ListEvents(ctx context.Context, limit int, level, folderID, deviceID string) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT id, timestamp, level, device_id, folder_id, rel_path, message FROM events WHERE 1=1`
	var args []any
	if level != "" {
		query += ` AND level = ?`
		args = append(args, level)
	}
	if folderID != "" {
		query += ` AND folder_id = ?`
		args = append(args, folderID)
	}
	if deviceID != "" {
		query += ` AND device_id = ?`
		args = append(args, deviceID)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var e Event
		var ts int64
		if err := rows.Scan(&e.ID, &ts, &e.Level, &e.DeviceID, &e.FolderID, &e.RelPath, &e.Message); err != nil {
			return nil, err
		}
		e.Timestamp = time.Unix(ts, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}
