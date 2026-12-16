package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// MailDomain returns one mail domain.
func (s *Store) MailDomain(ctx context.Context, name string) (MailDomain, error) {
	var m MailDomain
	var active int
	var opts string
	err := s.db.QueryRowContext(ctx, `SELECT name, account, active, options FROM mail_domains WHERE name = ?`,
		name).Scan(&m.Name, &m.Account, &active, &opts)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.Active = active == 1
	m.Options = map[string]string{}
	_ = json.Unmarshal([]byte(opts), &m.Options)
	return m, err
}

// CreateMailDomain adds a mail domain; ErrExists if the name is taken by any account.
func (s *Store) CreateMailDomain(ctx context.Context, m MailDomain) error {
	opts, _ := json.Marshal(nonNil(m.Options))
	_, err := s.db.ExecContext(ctx, `INSERT INTO mail_domains(name, account, active, options) VALUES (?,?,?,?)`,
		m.Name, m.Account, b2i(m.Active), string(opts))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// UpdateMailDomain stores a domain's state and options (not its name or owner).
func (s *Store) UpdateMailDomain(ctx context.Context, m MailDomain) error {
	opts, _ := json.Marshal(nonNil(m.Options))
	r, err := s.db.ExecContext(ctx, `UPDATE mail_domains SET active = ?, options = ? WHERE name = ?`,
		b2i(m.Active), string(opts), m.Name)
	return affected(r, err)
}

// DeleteMailDomain removes the domain with its mailboxes.
func (s *Store) DeleteMailDomain(ctx context.Context, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM mail_domains WHERE name = ?`, name)
	return affected(r, err)
}

// CountMailDomains and CountMailboxes count an account's mail objects (for its limits).
func (s *Store) CountMailDomains(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM mail_domains WHERE account = ?`, account)
}

func (s *Store) CountMailboxes(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM mailboxes b JOIN mail_domains d ON d.name = b.domain
		WHERE d.account = ?`, account)
}

func (s *Store) count(ctx context.Context, q string, args ...any) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// Mailbox returns a mailbox by address, with its account.
func (s *Store) Mailbox(ctx context.Context, address string) (Mailbox, string, error) {
	local, domain, ok := strings.Cut(address, "@")
	if !ok {
		return Mailbox{}, "", ErrNotFound
	}
	var m Mailbox
	var account string
	var active, keep int
	var al, fw string
	err := s.db.QueryRowContext(ctx, `SELECT b.domain, b.name, b.maxsize_mb, b.used_mb, b.active, b.note, b.aliases,
		b.forwards, b.password_hash, b.keep, d.account FROM mailboxes b JOIN mail_domains d ON d.name = b.domain
		WHERE b.domain = ? AND b.name = ?`, domain, local).Scan(&m.Domain, &m.Name, &m.MaxSizeMB, &m.UsedMB,
		&active, &m.Note, &al, &fw, &m.Hash, &keep, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return m, "", ErrNotFound
	}
	m.Active, m.Keep = active == 1, keep == 1
	_ = json.Unmarshal([]byte(al), &m.Aliases)
	_ = json.Unmarshal([]byte(fw), &m.Forwards)
	return m, account, err
}

// PutMailbox adds or replaces a mailbox. A new mailbox's address, or a new alias, must
// not be another mailbox's address or alias in the domain (ErrExists).
func (s *Store) PutMailbox(ctx context.Context, m Mailbox) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT name, aliases FROM mailboxes WHERE domain = ? AND name != ?`,
		m.Domain, m.Name)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for rows.Next() {
		var n, al string
		if err := rows.Scan(&n, &al); err != nil {
			rows.Close()
			return err
		}
		taken[n] = true
		var as []string
		_ = json.Unmarshal([]byte(al), &as)
		for _, a := range as {
			taken[a] = true
		}
	}
	rows.Close()
	if taken[m.Name] {
		return ErrExists
	}
	for _, a := range m.Aliases {
		if taken[a] || a == m.Name {
			return ErrExists
		}
	}
	al, _ := json.Marshal(nonNilList(m.Aliases))
	fw, _ := json.Marshal(nonNilList(m.Forwards))
	_, err = tx.ExecContext(ctx, `INSERT INTO mailboxes(domain, name, maxsize_mb, used_mb, active, note, aliases,
		forwards, password_hash, keep) VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(domain, name) DO UPDATE SET maxsize_mb=excluded.maxsize_mb, active=excluded.active,
		note=excluded.note, aliases=excluded.aliases, forwards=excluded.forwards,
		password_hash=excluded.password_hash, keep=excluded.keep`,
		m.Domain, m.Name, m.MaxSizeMB, m.UsedMB, b2i(m.Active), m.Note, string(al), string(fw), m.Hash, b2i(m.Keep))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteMailbox removes a mailbox.
func (s *Store) DeleteMailbox(ctx context.Context, address string) error {
	local, domain, _ := strings.Cut(address, "@")
	r, err := s.db.ExecContext(ctx, `DELETE FROM mailboxes WHERE domain = ? AND name = ?`, domain, local)
	return affected(r, err)
}

func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
