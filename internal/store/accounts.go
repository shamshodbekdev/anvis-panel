package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrExists: an object with that key already exists.
var ErrExists = errors.New("already exists")

// CreateAccount adds an account.
func (s *Store) CreateAccount(ctx context.Context, a Account) error {
	if a.CreatedAt == "" {
		a.CreatedAt = time.Now().UTC().Format("2006-01-02 15:04:05")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO accounts(name, level, owner, preset, uid, gid, home, shell,
		fullname, comment, active, created_at, limits, quota_used_mb, quota_total_mb)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.Name, a.Level, a.Owner, a.Preset, a.UID, a.GID, a.Home, a.Shell, a.Fullname, a.Comment,
		b2i(a.Active), a.CreatedAt, a.Limits.encode(), a.QuotaUsedMB, a.QuotaTotalMB)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrExists
	}
	return err
}

// UpdateAccount changes an account inside one transaction: fn gets the current row and
// edits it in place. The name cannot change.
func (s *Store) UpdateAccount(ctx context.Context, name string, fn func(*Account) error) (Account, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	a, err := scanAccount(tx.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if err := fn(&a); err != nil {
		return a, err
	}
	a.Name = name
	_, err = tx.ExecContext(ctx, `UPDATE accounts SET level=?, owner=?, preset=?, uid=?, gid=?, home=?, shell=?,
		fullname=?, comment=?, active=?, limits=?, quota_used_mb=?, quota_total_mb=? WHERE name=?`,
		a.Level, a.Owner, a.Preset, a.UID, a.GID, a.Home, a.Shell, a.Fullname, a.Comment, b2i(a.Active),
		a.Limits.encode(), a.QuotaUsedMB, a.QuotaTotalMB, name)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// AccountResources counts what an account still owns (sites, mail domains, databases,
// DNS zones, FTP users): an account is removed only once its resources are.
func (s *Store) AccountResources(ctx context.Context, name string) (map[string]int, error) {
	out := map[string]int{}
	for _, t := range []string{"sites", "mail_domains", "databases", "dns_domains", "ftp_users"} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t+` WHERE account = ?`, name).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out[t] = n
		}
	}
	return out, nil
}

// DeleteAccount removes an account and the records of everything it owned. It reports
// whether there was an account.
func (s *Store) DeleteAccount(ctx context.Context, name string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for _, t := range []string{"certificates", "mail_domains", "db_users", "databases", // mailboxes cascade
		"ftp_users", "dns_domains", "sites", "cron_jobs", "guard_samples", "traffic"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE account = ?`, name); err != nil {
			return false, err
		}
	}
	for _, t := range []string{"totp", "totp_recovery"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE name = ?`, name); err != nil {
			return false, err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE name = ?`, name)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, tx.Commit()
}

// AuditEntry is one line of the audit log. Params must not hold secrets.
type AuditEntry struct {
	Actor, IP, Action, Target string
	Params                    map[string]string
	Result                    string // "ok" or the error
	At                        string // RFC 3339, UTC (set by the store)
}

// Audit appends to the audit log.
func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	if e.Result == "" {
		e.Result = "ok"
	}
	p, _ := json.Marshal(nonNil(e.Params))
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_log(at, actor, ip, action, target, params, result)
		VALUES (?,?,?,?,?,?,?)`, time.Now().UTC().Format(time.RFC3339Nano), e.Actor, e.IP, e.Action, e.Target,
		string(p), e.Result)
	return err
}

// AuditLog returns the newest entries first.
func (s *Store) AuditLog(ctx context.Context, limit int) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, actor, ip, action, target, params, result FROM audit_log
		ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var p string
		if err := rows.Scan(&e.At, &e.Actor, &e.IP, &e.Action, &e.Target, &p, &e.Result); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(p), &e.Params)
		out = append(out, e)
	}
	return out, rows.Err()
}
