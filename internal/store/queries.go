package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type scanner interface{ Scan(...any) error }

// ---- presets ------------------------------------------------------------------

func scanPreset(r scanner) (Preset, error) {
	var p Preset
	var limits string
	err := r.Scan(&p.Name, &p.Level, &p.Comment, &limits)
	p.Limits = decodeLimits(limits)
	return p, err
}

// Presets lists presets by name.
func (s *Store) Presets(ctx context.Context) ([]Preset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, level, comment, limits FROM presets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Preset
	for rows.Next() {
		p, err := scanPreset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Preset returns one preset.
func (s *Store) Preset(ctx context.Context, name string) (Preset, error) {
	p, err := scanPreset(s.db.QueryRowContext(ctx,
		`SELECT name, level, comment, limits FROM presets WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// ---- accounts -----------------------------------------------------------------

const accountCols = `name, level, owner, preset, uid, gid, home, shell, fullname, comment, active,
	created_at, limits, quota_used_mb, quota_total_mb`

func scanAccount(r scanner) (Account, error) {
	var a Account
	var active int
	var limits string
	err := r.Scan(&a.Name, &a.Level, &a.Owner, &a.Preset, &a.UID, &a.GID, &a.Home, &a.Shell,
		&a.Fullname, &a.Comment, &active, &a.CreatedAt, &limits, &a.QuotaUsedMB, &a.QuotaTotalMB)
	a.Active = active == 1
	a.Limits = decodeLimits(limits)
	return a, err
}

// AccountFilter narrows Accounts.
type AccountFilter struct {
	Owner    *string // only the clients of this reseller ("" = the provider's)
	MaxLevel int     // only accounts below this level (0 = any)
}

// Accounts lists accounts by name.
func (s *Store) Accounts(ctx context.Context, f AccountFilter) ([]Account, error) {
	q := `SELECT ` + accountCols + ` FROM accounts WHERE 1=1`
	var args []any
	if f.Owner != nil {
		q += ` AND owner = ?`
		args = append(args, *f.Owner)
	}
	if f.MaxLevel > 0 {
		q += ` AND level < ?`
		args = append(args, f.MaxLevel)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Account returns one account.
func (s *Store) Account(ctx context.Context, name string) (Account, error) {
	a, err := scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ---- sites --------------------------------------------------------------------

// Sites lists the sites of account ("" = every site), by name, with their aliases.
func (s *Store) Sites(ctx context.Context, account string) ([]Site, error) {
	q := `SELECT name, name_idn, account, docroot, email, ipaddr, php, php_mode, php_version, secure,
		ssl_cert, redirect_http, active, options FROM sites`
	var args []any
	if account != "" {
		q += ` WHERE account = ?`
		args = append(args, account)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Site
	idx := map[string]int{}
	for rows.Next() {
		var st Site
		var php, secure, redirect, active int
		var opts string
		if err := rows.Scan(&st.Name, &st.NameIDN, &st.Account, &st.Docroot, &st.Email, &st.IPAddr, &php,
			&st.PHPMode, &st.PHPVersion, &secure, &st.SSLCert, &redirect, &active, &opts); err != nil {
			return nil, err
		}
		st.PHP, st.Secure, st.RedirectHTTP, st.Active = php == 1, secure == 1, redirect == 1, active == 1
		st.Options = map[string]string{}
		_ = json.Unmarshal([]byte(opts), &st.Options)
		idx[st.Name] = len(out)
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	arows, err := s.db.QueryContext(ctx, `SELECT name, site FROM site_aliases ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var name, site string
		if err := arows.Scan(&name, &site); err != nil {
			return nil, err
		}
		if i, ok := idx[site]; ok {
			out[i].Aliases = append(out[i].Aliases, name)
		}
	}
	return out, arows.Err()
}

// SiteOwner returns the account a site or alias name belongs to.
func (s *Store) SiteOwner(ctx context.Context, name string) (string, error) {
	var owner string
	err := s.db.QueryRowContext(ctx, `SELECT account FROM sites WHERE name = ?
		UNION ALL SELECT s.account FROM site_aliases a JOIN sites s ON s.name = a.site WHERE a.name = ?
		LIMIT 1`, name, name).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

// ---- certificates -------------------------------------------------------------

// Certificates lists the certificates of an account.
//
// account "" lists every account's certificates (by account, then name).
func (s *Store) Certificates(ctx context.Context, account string) ([]Certificate, error) {
	q := `SELECT account, name, kind, names, not_after, letsencrypt, le_state FROM certificates`
	var args []any
	if account != "" {
		q += ` WHERE account = ?`
		args = append(args, account)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY account, name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Certificate
	for rows.Next() {
		var c Certificate
		var le int
		if err := rows.Scan(&c.Account, &c.Name, &c.Kind, &c.Names, &c.NotAfter, &le, &c.LEState); err != nil {
			return nil, err
		}
		c.LetsEncrypt = le == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- mail ---------------------------------------------------------------------

// MailDomains lists the mail domains of an account.
func (s *Store) MailDomains(ctx context.Context, account string) ([]MailDomain, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, account, active, options FROM mail_domains WHERE account = ? ORDER BY name`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailDomain
	for rows.Next() {
		var m MailDomain
		var active int
		var opts string
		if err := rows.Scan(&m.Name, &m.Account, &active, &opts); err != nil {
			return nil, err
		}
		m.Active = active == 1
		m.Options = map[string]string{}
		_ = json.Unmarshal([]byte(opts), &m.Options)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Mailboxes lists the mailboxes of an account's mail domains.
func (s *Store) Mailboxes(ctx context.Context, account string) ([]Mailbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.domain, b.name, b.maxsize_mb, b.used_mb, b.active, b.note,
		b.aliases, b.forwards, b.password_hash, b.keep FROM mailboxes b JOIN mail_domains d ON d.name = b.domain
		WHERE d.account = ? ORDER BY b.domain, b.name`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mailbox
	for rows.Next() {
		var m Mailbox
		var active, keep int
		var al, fw string
		if err := rows.Scan(&m.Domain, &m.Name, &m.MaxSizeMB, &m.UsedMB, &active, &m.Note, &al, &fw, &m.Hash, &keep); err != nil {
			return nil, err
		}
		m.Active, m.Keep = active == 1, keep == 1
		_ = json.Unmarshal([]byte(al), &m.Aliases)
		_ = json.Unmarshal([]byte(fw), &m.Forwards)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- databases, FTP, DNS --------------------------------------------------------

// Databases lists the databases of an account.
func (s *Store) Databases(ctx context.Context, account string) ([]Database, error) {
	return listTriples(ctx, s.db, `SELECT server, name, account FROM databases WHERE account = ?
		ORDER BY name, server`, account, func(a, b, c string) Database { return Database{a, b, c} })
}

// AllDatabases lists every account's databases (the administrator's view).
func (s *Store) AllDatabases(ctx context.Context) ([]Database, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server, name, account FROM databases ORDER BY name, server`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Database
	for rows.Next() {
		var d Database
		if err := rows.Scan(&d.Server, &d.Name, &d.Account); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DBUsers lists the database users of an account.
func (s *Store) DBUsers(ctx context.Context, account string) ([]DBUser, error) {
	return listTriples(ctx, s.db, `SELECT server, name, account FROM db_users WHERE account = ?
		ORDER BY name, server`, account, func(a, b, c string) DBUser { return DBUser{a, b, c} })
}

// DNSDomains lists the DNS zones of an account.
func (s *Store) DNSDomains(ctx context.Context, account string) ([]DNSDomain, error) {
	return listTriples(ctx, s.db, `SELECT name, account, dtype FROM dns_domains WHERE account = ?
		ORDER BY name`, account, func(a, b, c string) DNSDomain { return DNSDomain{a, b, c} })
}

// FTPUsers lists the FTP accounts of an account.
func (s *Store) FTPUsers(ctx context.Context, account string) ([]FTPUser, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, account, home, active, password_hash FROM ftp_users WHERE account = ? ORDER BY name`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FTPUser
	for rows.Next() {
		var f FTPUser
		var active int
		if err := rows.Scan(&f.Name, &f.Account, &f.Home, &active, &f.Hash); err != nil {
			return nil, err
		}
		f.Active = active == 1
		out = append(out, f)
	}
	return out, rows.Err()
}

func listTriples[T any](ctx context.Context, db *sql.DB, q, arg string, mk func(a, b, c string) T) ([]T, error) {
	rows, err := db.QueryContext(ctx, q, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var a, b, c string
		if err := rows.Scan(&a, &b, &c); err != nil {
			return nil, err
		}
		out = append(out, mk(a, b, c))
	}
	return out, rows.Err()
}

// SetPreset adds a preset or replaces the one with its name.
func (s *Store) SetPreset(ctx context.Context, p Preset) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO presets(name, level, comment, limits) VALUES (?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET level = excluded.level, comment = excluded.comment, limits = excluded.limits`,
		p.Name, p.Level, p.Comment, p.Limits.encode())
	return err
}

// DeletePreset removes a preset that no account uses (ErrExists while one does,
// ErrNotFound when there is none).
func (s *Store) DeletePreset(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var users int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE preset = ?`, name).Scan(&users); err != nil {
		return err
	}
	if users > 0 {
		return ErrExists
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM presets WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// PresetUsers counts the accounts on a preset.
func (s *Store) PresetUsers(ctx context.Context, name string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE preset = ?`, name).Scan(&n)
	return n, err
}
