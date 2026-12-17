package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// DNSDomainByName returns a zone and its owner.
func (s *Store) DNSDomainByName(ctx context.Context, name string) (DNSDomain, error) {
	var d DNSDomain
	err := s.db.QueryRowContext(ctx, `SELECT name, account, dtype FROM dns_domains WHERE name = ?`, name).
		Scan(&d.Name, &d.Account, &d.DType)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// CreateDNSDomain records a zone; ErrExists if any account has the name.
func (s *Store) CreateDNSDomain(ctx context.Context, d DNSDomain) error {
	if d.DType == "" {
		d.DType = "master"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO dns_domains(name, account, dtype) VALUES (?,?,?)`, d.Name, d.Account, d.DType)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// DeleteDNSDomain forgets a zone.
func (s *Store) DeleteDNSDomain(ctx context.Context, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM dns_domains WHERE name = ?`, name)
	return affected(r, err)
}

// CountDNSDomains counts an account's zones (for its limit).
func (s *Store) CountDNSDomains(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM dns_domains WHERE account = ?`, account)
}
