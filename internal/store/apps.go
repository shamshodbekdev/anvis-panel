package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// App is a program an account runs in its container.
type App struct {
	ID                int64
	Account, Name     string
	Runtime, Version  string // python 3.12, node 22, other ""
	Command, Dir, Env string // Dir relative to the home; Env KEY=value lines
	Domain            string // the site it serves, or ""
	Socket, Active    bool
}

const appCols = `id, account, name, runtime, version, command, dir, env, domain, socket, active`

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	err := row.Scan(&a.ID, &a.Account, &a.Name, &a.Runtime, &a.Version, &a.Command, &a.Dir, &a.Env, &a.Domain, &a.Socket, &a.Active)
	return a, err
}

// Apps lists an account's apps by name.
func (s *Store) Apps(ctx context.Context, account string) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appCols+` FROM apps WHERE account = ? ORDER BY name`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// App returns one app.
func (s *Store) App(ctx context.Context, id int64) (App, error) {
	a, err := scanApp(s.db.QueryRowContext(ctx, `SELECT `+appCols+` FROM apps WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// CreateApp adds an app and returns it with its id; a name the account uses already is ErrExists.
func (s *Store) CreateApp(ctx context.Context, a App) (App, error) {
	r, err := s.db.ExecContext(ctx, `INSERT INTO apps(account, name, runtime, version, command, dir, env, domain, socket, active)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, a.Account, a.Name, a.Runtime, a.Version, a.Command, a.Dir, a.Env, a.Domain, b2i(a.Socket), b2i(a.Active))
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return a, ErrExists
	}
	if err != nil {
		return a, err
	}
	a.ID, err = r.LastInsertId()
	return a, err
}

// UpdateApp stores an app's fields (its account and name stay).
func (s *Store) UpdateApp(ctx context.Context, a App) error {
	r, err := s.db.ExecContext(ctx, `UPDATE apps SET runtime = ?, version = ?, command = ?, dir = ?, env = ?, domain = ?,
		socket = ?, active = ? WHERE id = ?`, a.Runtime, a.Version, a.Command, a.Dir, a.Env, a.Domain, b2i(a.Socket), b2i(a.Active), a.ID)
	return affected(r, err)
}

// DeleteApp removes an app.
func (s *Store) DeleteApp(ctx context.Context, id int64) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM apps WHERE id = ?`, id)
	return affected(r, err)
}

// DeleteAccountApps removes all of an account's apps, its Redis and its container's mark
// (the account goes).
func (s *Store) DeleteAccountApps(ctx context.Context, account string) error {
	for _, q := range []string{`DELETE FROM apps WHERE account = ?`, `DELETE FROM account_redis WHERE account = ?`,
		`DELETE FROM account_containers WHERE account = ?`} {
		if _, err := s.db.ExecContext(ctx, q, account); err != nil {
			return err
		}
	}
	return nil
}

// MarkInContainer notes that the account's processes run in its container (since at).
func (s *Store) MarkInContainer(ctx context.Context, account string, at int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO account_containers(account, moved_at) VALUES (?, ?)
		ON CONFLICT(account) DO NOTHING`, account, at)
	return err
}

// UnmarkInContainer takes the mark away (a move that failed).
func (s *Store) UnmarkInContainer(ctx context.Context, account string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM account_containers WHERE account = ?`, account)
	return err
}

// ContainerSince is when the account moved into its container (0: not moved).
func (s *Store) ContainerSince(ctx context.Context, account string) (int64, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT moved_at FROM account_containers WHERE account = ?`, account).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at, err
}

// InContainer tells whether the account's processes run in its container.
func (s *Store) InContainer(ctx context.Context, account string) (bool, error) {
	n, err := s.count(ctx, `SELECT COUNT(*) FROM account_containers WHERE account = ?`, account)
	return n > 0, err
}

// CountApps counts an account's apps.
func (s *Store) CountApps(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM apps WHERE account = ?`, account)
}

// AccountRedis is the memory (MB) of the account's Redis; 0: none.
func (s *Store) AccountRedis(ctx context.Context, account string) (int, error) {
	var mb int
	err := s.db.QueryRowContext(ctx, `SELECT memory_mb FROM account_redis WHERE account = ?`, account).Scan(&mb)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return mb, err
}

// SetAccountRedis turns the account's Redis on with mb of memory, or off (0).
func (s *Store) SetAccountRedis(ctx context.Context, account string, mb int) error {
	if mb <= 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM account_redis WHERE account = ?`, account)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO account_redis(account, memory_mb) VALUES (?, ?)
		ON CONFLICT(account) DO UPDATE SET memory_mb = excluded.memory_mb`, account, mb)
	return err
}

// AppOfSite names the active socket app that serves a site, or "".
func (s *Store) AppOfSite(ctx context.Context, account, site string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM apps WHERE account = ? AND domain = ? AND socket = 1 AND active = 1
		ORDER BY id LIMIT 1`, account, site).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// PHPVersionsOf lists the PHP versions (x.y) the account's sites with PHP use, in order; a
// site on the server's default PHP ("native") counts as 8.3, the container's default.
func (s *Store) PHPVersionsOf(ctx context.Context, account string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT CASE WHEN php_version GLOB '[0-9].[0-9]' THEN php_version ELSE '8.3' END AS v
		FROM sites WHERE account = ? AND php = 1 ORDER BY v`, account)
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
