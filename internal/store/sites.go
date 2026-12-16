package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// NameTakenError: a site or alias name is already used by another site.
type NameTakenError struct {
	Name  string
	Alias bool // the name was asked for as an alias
}

func (e *NameTakenError) Error() string { return fmt.Sprintf("name %s is already used", e.Name) }

// Site returns one site with its aliases.
func (s *Store) Site(ctx context.Context, name string) (Site, error) {
	return readSite(ctx, s.db, name)
}

// SiteFor returns the site a name belongs to, as its name or as one of its aliases.
func (s *Store) SiteFor(ctx context.Context, name string) (string, error) {
	var site string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM sites WHERE name = ?
		UNION ALL SELECT site FROM site_aliases WHERE name = ? LIMIT 1`, name, name).Scan(&site)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return site, err
}

// CountSites is the number of sites an account has.
func (s *Store) CountSites(ctx context.Context, account string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE account = ?`, account).Scan(&n)
	return n, err
}

type execQuerier interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// readSite loads one site and its aliases through q (a transaction or the database).
func readSite(ctx context.Context, q execQuerier, name string) (Site, error) {
	var st Site
	var php, secure, redirect, active int
	var opts string
	err := q.QueryRowContext(ctx, `SELECT name, name_idn, account, docroot, email, ipaddr, php, php_mode,
		php_version, secure, ssl_cert, redirect_http, active, options FROM sites WHERE name = ?`, name).Scan(
		&st.Name, &st.NameIDN, &st.Account, &st.Docroot, &st.Email, &st.IPAddr, &php, &st.PHPMode,
		&st.PHPVersion, &secure, &st.SSLCert, &redirect, &active, &opts)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	st.PHP, st.Secure, st.RedirectHTTP, st.Active = php == 1, secure == 1, redirect == 1, active == 1
	st.Options = map[string]string{}
	_ = json.Unmarshal([]byte(opts), &st.Options)
	rows, err := q.QueryContext(ctx, `SELECT name FROM site_aliases WHERE site = ? ORDER BY name`, name)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return st, err
		}
		st.Aliases = append(st.Aliases, a)
	}
	return st, rows.Err()
}

// checkNames refuses a name or alias that another site (not `self`) already uses, as a
// site name or as an alias.
func checkNames(ctx context.Context, q execQuerier, self, name string, aliases []string) error {
	used := func(n string) (bool, error) {
		var c int
		err := q.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM sites WHERE name = ? AND name <> ?) +
			(SELECT COUNT(*) FROM site_aliases WHERE name = ? AND site <> ?)`, n, self, n, self).Scan(&c)
		return c > 0, err
	}
	if taken, err := used(name); err != nil || taken {
		if err == nil {
			err = &NameTakenError{Name: name}
		}
		return err
	}
	for _, a := range aliases {
		if taken, err := used(a); err != nil || taken {
			if err == nil {
				err = &NameTakenError{Name: a, Alias: true}
			}
			return err
		}
	}
	return nil
}

func writeSite(ctx context.Context, q execQuerier, st Site, insert bool) error {
	opts, _ := json.Marshal(nonNil(st.Options))
	var err error
	if insert {
		_, err = q.ExecContext(ctx, `INSERT INTO sites(name, name_idn, account, docroot, email, ipaddr, php,
			php_mode, php_version, secure, ssl_cert, redirect_http, active, options) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			st.Name, st.NameIDN, st.Account, st.Docroot, st.Email, st.IPAddr, b2i(st.PHP), st.PHPMode,
			st.PHPVersion, b2i(st.Secure), st.SSLCert, b2i(st.RedirectHTTP), b2i(st.Active), string(opts))
	} else {
		_, err = q.ExecContext(ctx, `UPDATE sites SET name_idn=?, account=?, docroot=?, email=?, ipaddr=?, php=?,
			php_mode=?, php_version=?, secure=?, ssl_cert=?, redirect_http=?, active=?, options=? WHERE name=?`,
			st.NameIDN, st.Account, st.Docroot, st.Email, st.IPAddr, b2i(st.PHP), st.PHPMode, st.PHPVersion,
			b2i(st.Secure), st.SSLCert, b2i(st.RedirectHTTP), b2i(st.Active), string(opts), st.Name)
	}
	if err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM site_aliases WHERE site = ?`, st.Name); err != nil {
		return err
	}
	for _, a := range st.Aliases {
		if a == st.Name {
			continue
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO site_aliases(name, site) VALUES (?,?)`, a, st.Name); err != nil {
			return err
		}
	}
	return nil
}

// CreateSite adds a site; a name or alias in use answers *NameTakenError.
func (s *Store) CreateSite(ctx context.Context, st Site) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkNames(ctx, tx, "", st.Name, st.Aliases); err != nil {
		return err
	}
	if err := writeSite(ctx, tx, st, true); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateSite changes a site inside one transaction: fn edits the current record in
// place. The name cannot change; new aliases must be free.
func (s *Store) UpdateSite(ctx context.Context, name string, fn func(*Site) error) (Site, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Site{}, err
	}
	defer tx.Rollback()
	st, err := readSite(ctx, tx, name)
	if err != nil {
		return st, err
	}
	if err := fn(&st); err != nil {
		return st, err
	}
	st.Name = name
	if err := checkNames(ctx, tx, name, name, st.Aliases); err != nil {
		return st, err
	}
	if err := writeSite(ctx, tx, st, false); err != nil {
		return st, err
	}
	return st, tx.Commit()
}

// DeleteSite removes a site and its aliases; false if there was none.
func (s *Store) DeleteSite(ctx context.Context, name string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM sites WHERE name = ?`, name)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// PutCertificate adds or replaces an account's certificate record.
func (s *Store) PutCertificate(ctx context.Context, c Certificate) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO certificates(account, name, kind, names, not_after, letsencrypt, le_state)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(account, name) DO UPDATE SET kind=excluded.kind, names=excluded.names,
		not_after=excluded.not_after, letsencrypt=excluded.letsencrypt, le_state=excluded.le_state`,
		c.Account, c.Name, c.Kind, c.Names, c.NotAfter, b2i(c.LetsEncrypt), c.LEState)
	return err
}
