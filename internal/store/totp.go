package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// TOTP is a name's two-factor state.
type TOTP struct {
	Secret   string
	Enabled  bool
	LastStep int64
	Recovery int // unused recovery codes
}

// TOTPOf returns name's two-factor state; ErrNotFound when it has none.
func (s *Store) TOTPOf(ctx context.Context, name string) (TOTP, error) {
	var t TOTP
	var on int
	err := s.db.QueryRowContext(ctx, `SELECT secret, enabled, last_step FROM totp WHERE name = ?`, name).
		Scan(&t.Secret, &on, &t.LastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.Enabled = on == 1
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM totp_recovery WHERE name = ?`, name).Scan(&t.Recovery)
	return t, err
}

// TOTPEnabled reports whether name signs in with a second factor.
func (s *Store) TOTPEnabled(ctx context.Context, name string) (bool, error) {
	t, err := s.TOTPOf(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return t.Enabled, err
}

// SetPendingTOTP keeps a new secret for name, not yet in force. Refused (ErrExists)
// while one is in force.
func (s *Store) SetPendingTOTP(ctx context.Context, name, secret string) error {
	r, err := s.db.ExecContext(ctx, `INSERT INTO totp(name, secret, enabled, last_step, created_at) VALUES (?,?,0,0,?)
		ON CONFLICT(name) DO UPDATE SET secret = excluded.secret, last_step = 0, created_at = excluded.created_at
		WHERE enabled = 0`, name, secret, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrExists
	}
	return nil
}

func recoveryHash(code string) string {
	h := sha256.Sum256([]byte(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))))
	return hex.EncodeToString(h[:])
}

// EnableTOTP puts the pending secret in force (step: the period of the code that
// proved it) with these recovery codes. ErrNotFound without a pending secret.
func (s *Store) EnableTOTP(ctx context.Context, name string, step int64, recovery []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `UPDATE totp SET enabled = 1, last_step = ? WHERE name = ? AND enabled = 0`, step, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM totp_recovery WHERE name = ?`, name); err != nil {
		return err
	}
	for _, c := range recovery {
		if _, err := tx.ExecContext(ctx, `INSERT INTO totp_recovery(name, hash) VALUES (?,?)`, name, recoveryHash(c)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UseTOTPStep records that a code of period step was used; false when that period (or
// a later one) was used already: a code works once.
func (s *Store) UseTOTPStep(ctx context.Context, name string, step int64) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE totp SET last_step = ? WHERE name = ? AND enabled = 1 AND last_step < ?`,
		step, name, step)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

// UseRecoveryCode spends one of name's recovery codes; false when it is not one.
func (s *Store) UseRecoveryCode(ctx context.Context, name, code string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM totp_recovery WHERE name = ? AND hash = ?`, name, recoveryHash(code))
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

// DeleteTOTP turns name's second factor off.
func (s *Store) DeleteTOTP(ctx context.Context, name string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM totp_recovery WHERE name = ?`, name); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM totp WHERE name = ?`, name)
	return err
}
