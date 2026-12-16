package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ---- FTP --------------------------------------------------------------------------

// FTPUser returns one FTP user (names are unique across accounts).
func (s *Store) FTPUser(ctx context.Context, name string) (FTPUser, error) {
	var f FTPUser
	var active int
	err := s.db.QueryRowContext(ctx, `SELECT name, account, home, active, password_hash FROM ftp_users WHERE name = ?`,
		name).Scan(&f.Name, &f.Account, &f.Home, &active, &f.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	f.Active = active == 1
	return f, err
}

// CreateFTPUser adds a user; ErrExists if the name is taken by any account.
func (s *Store) CreateFTPUser(ctx context.Context, f FTPUser) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ftp_users(name, account, home, active, password_hash) VALUES (?,?,?,?,?)`,
		f.Name, f.Account, f.Home, b2i(f.Active), f.Hash)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// UpdateFTPUser stores a user's home, state and hash.
func (s *Store) UpdateFTPUser(ctx context.Context, f FTPUser) error {
	r, err := s.db.ExecContext(ctx, `UPDATE ftp_users SET home = ?, active = ?, password_hash = ? WHERE name = ?`,
		f.Home, b2i(f.Active), f.Hash, f.Name)
	return affected(r, err)
}

func (s *Store) DeleteFTPUser(ctx context.Context, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM ftp_users WHERE name = ?`, name)
	return affected(r, err)
}

func (s *Store) CountFTPUsers(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM ftp_users WHERE account = ?`, account)
}

// ---- databases ----------------------------------------------------------------------

// DatabaseOwner returns the account of a database.
func (s *Store) DatabaseOwner(ctx context.Context, server, name string) (string, error) {
	var a string
	err := s.db.QueryRowContext(ctx, `SELECT account FROM databases WHERE server = ? AND name = ?`, server, name).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return a, err
}

// CreateDatabase adds a database record; ErrExists if the name is taken on the server.
func (s *Store) CreateDatabase(ctx context.Context, d Database) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO databases(server, name, account) VALUES (?,?,?)`, d.Server, d.Name, d.Account)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// DeleteDatabase removes a database and the grants on it; it returns the users left
// without any database (the caller removes them, as the previous panel did).
func (s *Store) DeleteDatabase(ctx context.Context, server, name string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	users, err := column(ctx, tx, `SELECT user FROM db_grants WHERE server = ? AND db = ? ORDER BY user`, server, name)
	if err != nil {
		return nil, err
	}
	r, err := tx.ExecContext(ctx, `DELETE FROM databases WHERE server = ? AND name = ?`, server, name)
	if err := affected(r, err); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM db_grants WHERE server = ? AND db = ?`, server, name); err != nil {
		return nil, err
	}
	var orphans []string
	for _, u := range users {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM db_grants WHERE server = ? AND user = ?`, server, u).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			orphans = append(orphans, u)
		}
	}
	return orphans, tx.Commit()
}

// PutDBUser adds a database user record (unless it exists) and grants it the database.
func (s *Store) PutDBUser(ctx context.Context, u DBUser, db string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	err = tx.QueryRowContext(ctx, `SELECT account FROM db_users WHERE server = ? AND name = ?`, u.Server, u.Name).Scan(&owner)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, `INSERT INTO db_users(server, name, account) VALUES (?,?,?)`,
			u.Server, u.Name, u.Account); err != nil {
			return err
		}
	case err != nil:
		return err
	case owner != u.Account:
		return ErrExists
	}
	if db != "" {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO db_grants(server, db, user) VALUES (?,?,?)`,
			u.Server, db, u.Name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DBUserOwner returns the account of a database user (ErrNotFound if there is none).
func (s *Store) DBUserOwner(ctx context.Context, server, name string) (string, error) {
	var a string
	err := s.db.QueryRowContext(ctx, `SELECT account FROM db_users WHERE server = ? AND name = ?`, server, name).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return a, err
}

func (s *Store) DeleteDBUser(ctx context.Context, server, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `DELETE FROM db_users WHERE server = ? AND name = ?`, server, name)
	if err := affected(r, err); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM db_grants WHERE server = ? AND user = ?`, server, name); err != nil {
		return err
	}
	return tx.Commit()
}

// DBGrants returns db -> its users for an account's databases on a server.
func (s *Store) DBGrants(ctx context.Context, server, account string) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.db, g.user FROM db_grants g JOIN databases d
		ON d.server = g.server AND d.name = g.db WHERE g.server = ? AND d.account = ? ORDER BY g.db, g.user`, server, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var db, u string
		if err := rows.Scan(&db, &u); err != nil {
			return nil, err
		}
		out[db] = append(out[db], u)
	}
	return out, rows.Err()
}

func (s *Store) CountDatabases(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM databases WHERE account = ?`, account)
}

func (s *Store) CountDBUsers(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM db_users WHERE account = ?`, account)
}

func column(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
