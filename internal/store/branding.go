package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Brand is the panel's look for the server (Owner "") or a reseller.
type Brand struct {
	Owner, Name, Color, Domain string
	Logo                       []byte
	LogoType                   string
	Updated                    int64 // unix seconds (a version for caches)
}

const brandCols = `owner, name, color, domain, logo, logo_type, updated`

func scanBrand(r scanner) (Brand, error) {
	var b Brand
	err := r.Scan(&b.Owner, &b.Name, &b.Color, &b.Domain, &b.Logo, &b.LogoType, &b.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

// BrandOf returns an owner's brand.
func (s *Store) BrandOf(ctx context.Context, owner string) (Brand, error) {
	return scanBrand(s.db.QueryRowContext(ctx, `SELECT `+brandCols+` FROM branding WHERE owner = ?`, owner))
}

// BrandByDomain returns the brand whose panel domain this is.
func (s *Store) BrandByDomain(ctx context.Context, domain string) (Brand, error) {
	if domain == "" {
		return Brand{}, ErrNotFound
	}
	return scanBrand(s.db.QueryRowContext(ctx, `SELECT `+brandCols+` FROM branding WHERE domain = ?`, domain))
}

// SetBrand stores a brand; ErrExists when another owner has its domain.
func (s *Store) SetBrand(ctx context.Context, b Brand) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO branding(`+brandCols+`) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(owner) DO UPDATE SET name = excluded.name, color = excluded.color, domain = excluded.domain,
		logo = excluded.logo, logo_type = excluded.logo_type, updated = excluded.updated`,
		b.Owner, b.Name, b.Color, b.Domain, b.Logo, b.LogoType, b.Updated)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// DeleteBrand removes an owner's brand (none: nothing to do).
func (s *Store) DeleteBrand(ctx context.Context, owner string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM branding WHERE owner = ?`, owner)
	return err
}
