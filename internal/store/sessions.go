package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// Session lifetimes: idle and absolute.
const (
	SessionIdle = time.Hour
	SessionMax  = 12 * time.Hour
)

func sessionHash(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])
}

// CreateSession starts a session for name (kind staff or account) and returns its id.
func (s *Store) CreateSession(ctx context.Context, name, kind string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	now := time.Now().Unix()
	// expired sessions go whenever a new one starts
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE seen_at < ? OR created_at < ?`,
		now-int64(SessionIdle.Seconds()), now-int64(SessionMax.Seconds())); err != nil {
		return "", err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id_hash, name, kind, created_at, seen_at) VALUES (?,?,?,?,?)`,
		sessionHash(id), name, kind, now, now)
	return id, err
}

// Session returns who a live session belongs to and marks it seen.
func (s *Store) Session(ctx context.Context, id string) (name, kind string, err error) {
	if len(id) != 64 {
		return "", "", ErrNotFound
	}
	now := time.Now().Unix()
	var created, seen int64
	err = s.db.QueryRowContext(ctx, `SELECT name, kind, created_at, seen_at FROM sessions WHERE id_hash = ?`,
		sessionHash(id)).Scan(&name, &kind, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if now-seen > int64(SessionIdle.Seconds()) || now-created > int64(SessionMax.Seconds()) {
		_ = s.DeleteSession(ctx, id)
		return "", "", ErrNotFound
	}
	if now-seen >= 30 { // not a write on every request
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET seen_at = ? WHERE id_hash = ?`, now, sessionHash(id))
	}
	return name, kind, nil
}

// DeleteSession ends a session.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, sessionHash(id))
	return err
}

// DeleteSessionsOf ends every session of name, and drops its unused sign-in keys (a
// new password, a deletion).
func (s *Store) DeleteSessionsOf(ctx context.Context, name string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_keys WHERE name = ?`, name); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE name = ?`, name)
	return err
}

// LoginKeyTTL is how long a one-time sign-in key waits to be used.
const LoginKeyTTL = 10 * time.Minute

// AddLoginKey registers a one-time sign-in key for name (session.newkey).
func (s *Store) AddLoginKey(ctx context.Context, name, key string) error {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_keys WHERE expires_at < ?`, now.Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO login_keys(key_hash, name, expires_at) VALUES (?,?,?)`,
		sessionHash(key), name, now.Add(LoginKeyTTL).Unix())
	return err
}

// UseLoginKey consumes name's key: true once, while it has not expired.
func (s *Store) UseLoginKey(ctx context.Context, name, key string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM login_keys WHERE key_hash = ? AND name = ? AND expires_at >= ?`,
		sessionHash(key), name, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}
