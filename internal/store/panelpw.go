package store

import (
	"context"
	"database/sql"
	"errors"
)

// SetPanelPassword stores the password hash of a panel-only account (a reseller).
func (s *Store) SetPanelPassword(ctx context.Context, name, password string) error {
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE accounts SET password_hash = ? WHERE name = ?`, hash, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PanelPasswordHash: the stored hash of a panel-only account; "" for an account the
// system checks (and ErrNotFound for no account).
func (s *Store) PanelPasswordHash(ctx context.Context, name string) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM accounts WHERE name = ?`, name).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}
