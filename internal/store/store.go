// Package store is AnvisPanel's state: a SQLite database in WAL mode.
//
// SQLite rather than a database server on purpose: the panel has to keep working while
// MySQL — one of the services it manages — is down, and it must not depend on the
// platform's container stack.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: the binary stays static (no CGO)
)

//go:embed schema/*.sql
var schemaFS embed.FS

// ErrNotFound is returned when a looked-up object does not exist.
var ErrNotFound = errors.New("not found")

// Store is the panel's database.
type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path and applies pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)" +
		"&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	if path == ":memory:" {
		// one shared in-memory database for every connection of the pool
		dsn = "file:anvis-" + strconv.FormatInt(time.Now().UnixNano(), 36) +
			"?mode=memory&cache=shared&_pragma=foreign_keys(ON)&_txlock=immediate"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the handle for packages that own their tables' queries.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("migrations table: %w", err)
	}
	files, err := fs.Glob(schemaFS, "schema/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		version := strings.TrimSuffix(strings.TrimPrefix(f, "schema/"), ".sql")
		var n int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		body, err := schemaFS.ReadFile(f)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations VALUES (?, ?)`,
			version, now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// Limits is a set of limit_* values ("" = unlimited).
type Limits map[string]string

func (l Limits) encode() string {
	if l == nil {
		return "{}"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// decodedLimits remembers parsed limit documents: accounts of one plan share the same
// JSON text, and lists decode it for every row. Callers get their own copy.
var decodedLimits sync.Map // string -> Limits (never mutated)

func decodeLimits(s string) Limits {
	if v, ok := decodedLimits.Load(s); ok {
		return maps.Clone(v.(Limits))
	}
	l := Limits{}
	_ = json.Unmarshal([]byte(s), &l)
	if len(s) <= 8192 {
		decodedLimits.Store(s, maps.Clone(l))
	}
	return l
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- models -------------------------------------------------------------------

// Preset is a plan template.
type Preset struct {
	Name    string
	Level   int
	Comment string
	Limits  Limits
}

// Account is a panel user: a hosting account, a reseller or an admin.
type Account struct {
	Name         string
	Level        int
	Owner        string
	Preset       string
	UID, GID     int
	Home         string
	Shell        string
	Fullname     string
	Comment      string
	Active       bool
	CreatedAt    string
	Limits       Limits
	QuotaUsedMB  float64
	QuotaTotalMB float64
}

// Site is a web domain.
type Site struct {
	Name         string
	NameIDN      string
	Account      string
	Docroot      string
	Email        string
	IPAddr       string
	PHP          bool
	PHPMode      string
	PHPVersion   string
	Secure       bool
	SSLCert      string
	RedirectHTTP bool
	Active       bool
	Options      map[string]string
	Aliases      []string
}

// Certificate is an SSL certificate of an account.
type Certificate struct {
	Account     string
	Name        string
	Kind        string // ssl_existing | ssl_selfsigned | ssl_csr
	Names       string
	NotAfter    string
	LetsEncrypt bool
	LEState     string
}

// MailDomain is a mail domain.
type MailDomain struct {
	Name    string
	Account string
	Active  bool
	Options map[string]string
}

// Mailbox is a mailbox of a mail domain.
type Mailbox struct {
	Domain    string
	Name      string
	MaxSizeMB float64
	UsedMB    float64
	Active    bool
	Note      string
	Aliases   []string
	Forwards  []string
	Hash      string // Dovecot's {CRAM-MD5} hash, written back when a suspension ends
	Keep      bool   // with forwards, a copy stays in the mailbox
}

// Database is a database of an account.
type Database struct {
	Server, Name, Account string
}

// DBUser is a database user.
type DBUser struct {
	Server, Name, Account string
}

// DBGrant: a database user may use a database.
type DBGrant struct {
	Server, DB, User string
}

// FTPUser is an FTP account.
type FTPUser struct {
	Name, Account, Home string
	Active              bool
	Hash                string // crypt(3), written back when a suspension ends
}

// DNSDomain is a DNS zone.
type DNSDomain struct {
	Name, Account, DType string
}

// Snapshot is the complete hosting state, as an importer reads it.
type Snapshot struct {
	Presets      []Preset
	Accounts     []Account
	Sites        []Site
	Certificates []Certificate
	MailDomains  []MailDomain
	Mailboxes    []Mailbox
	Databases    []Database
	DBUsers      []DBUser
	DBGrants     []DBGrant
	FTPUsers     []FTPUser
	DNSDomains   []DNSDomain
	CronJobs     []CronJob
	Apps         []App  // Python and Node.js sites of the previous panel, as apps
	Source       string // where it came from, e.g. "ispmanager"
}

// Counts summarises a snapshot (logged and shown after an import).
func (sn *Snapshot) Counts() map[string]int {
	return map[string]int{
		"presets": len(sn.Presets), "accounts": len(sn.Accounts), "sites": len(sn.Sites),
		"certificates": len(sn.Certificates), "mail_domains": len(sn.MailDomains),
		"mailboxes": len(sn.Mailboxes), "databases": len(sn.Databases), "db_users": len(sn.DBUsers),
		"db_grants": len(sn.DBGrants), "ftp_users": len(sn.FTPUsers), "dns_domains": len(sn.DNSDomains),
		"cron_jobs": len(sn.CronJobs), "apps": len(sn.Apps),
	}
}

// hosting tables a snapshot replaces (staff and audit log are the panel's own)
var snapshotTables = []string{
	"site_aliases", "sites", "certificates", "mailboxes", "mail_domains",
	"db_grants", "databases", "db_users", "ftp_users", "dns_domains", "cron_jobs", "apps", "accounts", "presets",
}

// ReplaceSnapshot replaces the whole hosting state in one transaction: readers see
// either the old state or the new one, never a mix.
func (s *Store) ReplaceSnapshot(ctx context.Context, sn *Snapshot) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, t := range snapshotTables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return fmt.Errorf("clear %s: %w", t, err)
		}
	}
	exec := func(q string, args ...any) {
		if err != nil {
			return
		}
		_, err = tx.ExecContext(ctx, q, args...)
	}
	for _, p := range sn.Presets {
		exec(`INSERT INTO presets(name, level, comment, limits) VALUES (?,?,?,?)`,
			p.Name, p.Level, p.Comment, p.Limits.encode())
	}
	for _, a := range sn.Accounts {
		exec(`INSERT INTO accounts(name, level, owner, preset, uid, gid, home, shell, fullname, comment,
			active, created_at, limits, quota_used_mb, quota_total_mb) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			a.Name, a.Level, a.Owner, a.Preset, a.UID, a.GID, a.Home, a.Shell, a.Fullname, a.Comment,
			b2i(a.Active), a.CreatedAt, a.Limits.encode(), a.QuotaUsedMB, a.QuotaTotalMB)
	}
	for _, st := range sn.Sites {
		opts, _ := json.Marshal(nonNil(st.Options))
		exec(`INSERT INTO sites(name, name_idn, account, docroot, email, ipaddr, php, php_mode, php_version,
			secure, ssl_cert, redirect_http, active, options) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			st.Name, st.NameIDN, st.Account, st.Docroot, st.Email, st.IPAddr, b2i(st.PHP), st.PHPMode,
			st.PHPVersion, b2i(st.Secure), st.SSLCert, b2i(st.RedirectHTTP), b2i(st.Active), string(opts))
		for _, al := range st.Aliases {
			exec(`INSERT INTO site_aliases(name, site) VALUES (?,?)`, al, st.Name)
		}
	}
	for _, c := range sn.Certificates {
		exec(`INSERT INTO certificates(account, name, kind, names, not_after, letsencrypt, le_state)
			VALUES (?,?,?,?,?,?,?)`, c.Account, c.Name, c.Kind, c.Names, c.NotAfter, b2i(c.LetsEncrypt), c.LEState)
	}
	for _, m := range sn.MailDomains {
		opts, _ := json.Marshal(nonNil(m.Options))
		exec(`INSERT INTO mail_domains(name, account, active, options) VALUES (?,?,?,?)`,
			m.Name, m.Account, b2i(m.Active), string(opts))
	}
	for _, m := range sn.Mailboxes {
		al, _ := json.Marshal(nonNilList(m.Aliases))
		fw, _ := json.Marshal(nonNilList(m.Forwards))
		exec(`INSERT INTO mailboxes(domain, name, maxsize_mb, used_mb, active, note, aliases, forwards,
			password_hash, keep) VALUES (?,?,?,?,?,?,?,?,?,?)`, m.Domain, m.Name, m.MaxSizeMB, m.UsedMB,
			b2i(m.Active), m.Note, string(al), string(fw), m.Hash, b2i(m.Keep))
	}
	for _, d := range sn.Databases {
		exec(`INSERT INTO databases(server, name, account) VALUES (?,?,?)`, d.Server, d.Name, d.Account)
	}
	for _, d := range sn.DBUsers {
		exec(`INSERT INTO db_users(server, name, account) VALUES (?,?,?)`, d.Server, d.Name, d.Account)
	}
	for _, g := range sn.DBGrants {
		exec(`INSERT OR IGNORE INTO db_grants(server, db, user) VALUES (?,?,?)`, g.Server, g.DB, g.User)
	}
	for _, f := range sn.FTPUsers {
		exec(`INSERT INTO ftp_users(name, account, home, active, password_hash) VALUES (?,?,?,?,?)`,
			f.Name, f.Account, f.Home, b2i(f.Active), f.Hash)
	}
	for _, d := range sn.DNSDomains {
		exec(`INSERT INTO dns_domains(name, account, dtype) VALUES (?,?,?)`, d.Name, d.Account, d.DType)
	}
	for _, j := range sn.CronJobs {
		exec(`INSERT INTO cron_jobs(account, schedule, command, description, active) VALUES (?,?,?,?,?)`,
			j.Account, j.Schedule, j.Command, j.Description, b2i(j.Active))
	}
	for _, a := range sn.Apps {
		exec(`INSERT INTO apps(account, name, runtime, version, command, dir, env, domain, socket, active)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, a.Account, a.Name, a.Runtime, a.Version, a.Command, a.Dir, a.Env, a.Domain,
			b2i(a.Socket), b2i(a.Active))
	}
	exec(`INSERT INTO meta(key, value) VALUES ('imported_at', ?), ('imported_from', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, now(), sn.Source)
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	return tx.Commit()
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func nonNilList(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// Meta returns a meta value ("" when unset).
func (s *Store) Meta(ctx context.Context, key string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	return v
}

// SetMeta sets a meta value; "" removes it.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, key)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
