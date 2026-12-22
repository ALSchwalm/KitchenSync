package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrTokenInvalid = errors.New("pairing token invalid, expired, or already used")
)

func (s *Store) CreatePairingToken(ctx context.Context, tokenHash, label string, ttl time.Duration) (PairingToken, error) {
	now := time.Now().UTC()
	pt := PairingToken{
		ID:        uuid.NewString(),
		TokenHash: tokenHash,
		Label:     label,
		ExpiresAt: now.Add(ttl),
		CreatedAt: now,
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pairing_tokens (id, token_hash, label, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		pt.ID, pt.TokenHash, pt.Label, pt.ExpiresAt.Unix(), pt.CreatedAt.Unix(),
	)
	if err != nil {
		return PairingToken{}, fmt.Errorf("insert pairing token: %w", err)
	}
	return pt, nil
}

// ConsumePairingTokenAndCreateDevice atomically validates/consumes a pairing token and creates a new active device.
func (s *Store) ConsumePairingTokenAndCreateDevice(ctx context.Context, pairingTokenHash, deviceName, deviceTokenHash, remoteAddr, appVersion string) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	var ptID, label string
	var expiresAt int64
	var usedAt sql.NullInt64

	err = tx.QueryRowContext(ctx,
		`SELECT id, label, expires_at, used_at FROM pairing_tokens WHERE token_hash = ?`,
		pairingTokenHash,
	).Scan(&ptID, &label, &expiresAt, &usedAt)
	if err == sql.ErrNoRows {
		return Device{}, ErrTokenInvalid
	}
	if err != nil {
		return Device{}, err
	}
	if usedAt.Valid || now.Unix() > expiresAt {
		return Device{}, ErrTokenInvalid
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE pairing_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`,
		now.Unix(), ptID,
	)
	if err != nil {
		return Device{}, err
	}
	rows, _ := res.RowsAffected()
	if rows != 1 {
		return Device{}, ErrTokenInvalid
	}

	name := label
	if name == "" {
		name = deviceName
	}
	if name == "" {
		name = "Device"
	}

	dev := Device{
		ID:         uuid.NewString(),
		Name:       name,
		TokenHash:  deviceTokenHash,
		Status:     DeviceStatusActive,
		LastSeenAt: &now,
		LastAddr:   remoteAddr,
		AppVersion: appVersion,
		CreatedAt:  now,
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO devices (id, name, token_hash, status, last_seen_at, last_addr, app_version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		dev.ID, dev.Name, dev.TokenHash, dev.Status, now.Unix(), dev.LastAddr, dev.AppVersion, dev.CreatedAt.Unix(),
	)
	if err != nil {
		return Device{}, fmt.Errorf("insert device: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Device{}, err
	}
	return dev, nil
}

func (s *Store) GetDeviceByTokenHash(ctx context.Context, tokenHash string) (Device, error) {
	return s.scanDevice(s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, status, last_seen_at, last_addr, app_version, created_at
		 FROM devices WHERE token_hash = ?`, tokenHash))
}

func (s *Store) GetDevice(ctx context.Context, id string) (Device, error) {
	return s.scanDevice(s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, status, last_seen_at, last_addr, app_version, created_at
		 FROM devices WHERE id = ?`, id))
}

func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, token_hash, status, last_seen_at, last_addr, app_version, created_at
		 FROM devices ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Device
	for rows.Next() {
		d, err := s.scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDeviceSeen(ctx context.Context, id, addr, appVersion string) error {
	now := time.Now().UTC().Unix()
	if appVersion != "" {
		_, err := s.db.ExecContext(ctx,
			`UPDATE devices SET last_seen_at = ?, last_addr = ?, app_version = ? WHERE id = ?`,
			now, addr, appVersion, id)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE devices SET last_seen_at = ?, last_addr = ? WHERE id = ?`,
		now, addr, id)
	return err
}

func (s *Store) RenameDevice(ctx context.Context, id, name string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RevokeDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET status = ? WHERE id = ?`, DeviceStatusRevoked, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanDevice(row scanner) (Device, error) {
	var d Device
	var lastSeen sql.NullInt64
	var createdAt int64
	err := row.Scan(&d.ID, &d.Name, &d.TokenHash, &d.Status, &lastSeen, &d.LastAddr, &d.AppVersion, &createdAt)
	if err == sql.ErrNoRows {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, err
	}
	if lastSeen.Valid {
		t := time.Unix(lastSeen.Int64, 0).UTC()
		d.LastSeenAt = &t
	}
	d.CreatedAt = time.Unix(createdAt, 0).UTC()
	return d, nil
}
