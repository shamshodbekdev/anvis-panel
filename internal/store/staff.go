package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Staff is a login of AnvisPanel itself: an administrator, or a platform service.
type Staff struct {
	Name  string
	Level int
}

// argon2id parameters (RFC 9106 second recommended option, 64 MiB)
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
)

// HashPassword returns an encoded Argon2id hash: $argon2id$v=19$m=…,t=…,p=…$salt$key.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime,
		argonThreads, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword checks password against an encoded Argon2id hash in constant time.
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var mem uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil {
		return false
	}
	// refuse absurd parameters from a tampered database (memory exhaustion)
	if mem == 0 || mem > 1<<20 || t == 0 || t > 16 || p == 0 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[4])
	want, err2 := enc.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 || len(want) > 64 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, mem, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash is verified against when the login does not exist, so an unknown name
// costs the same time as a wrong password.
var dummyHash, _ = HashPassword("anvis-timing-equaliser")

// MinPasswordLen is the shortest staff password accepted.
const MinPasswordLen = 12

// SetStaff creates or updates a staff login.
func (s *Store) SetStaff(ctx context.Context, name string, level int, password string) error {
	if len(password) < MinPasswordLen {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLen)
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO staff(name, level, password_hash, created_at) VALUES (?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET level = excluded.level, password_hash = excluded.password_hash`,
		name, level, hash, now())
	return err
}

// DeleteStaff removes a staff login.
func (s *Store) DeleteStaff(ctx context.Context, name string) error {
	if err := s.DeleteTOTP(ctx, name); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM staff WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrBadCredentials is returned for a wrong name or password (never which one).
var ErrBadCredentials = errors.New("bad credentials")

// AuthenticateStaff checks a staff login.
func (s *Store) AuthenticateStaff(ctx context.Context, name, password string) (Staff, error) {
	var st Staff
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT name, level, password_hash FROM staff WHERE name = ?`, name).
		Scan(&st.Name, &st.Level, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		VerifyPassword(dummyHash, password)
		return Staff{}, ErrBadCredentials
	}
	if err != nil {
		return Staff{}, err
	}
	if !VerifyPassword(hash, password) {
		return Staff{}, ErrBadCredentials
	}
	return st, nil
}

// StaffRecord returns a staff login and its stored hash, without checking a password
// (callers that cache verified logins key the cache on the hash, so a password changed
// by another process invalidates them at once).
func (s *Store) StaffRecord(ctx context.Context, name string) (Staff, string, error) {
	var st Staff
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT name, level, password_hash FROM staff WHERE name = ?`, name).
		Scan(&st.Name, &st.Level, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return st, "", ErrNotFound
	}
	return st, hash, err
}
