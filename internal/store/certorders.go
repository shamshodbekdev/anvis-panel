package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// CertOrder is a Let's Encrypt order.
type CertOrder struct {
	Account, Name string
	Site          string // put the certificate on this site once issued ("" = no)
	Names         string // space separated, subject first
	Email         string
	KeyLen        int
	State         string // pending | issued | failed
	Attempts      int
	NextAt        int64 // unix seconds
	Error         string
	Started       time.Time // when the order was (re)started
}

const orderCols = `account, name, site, names, email, keylen, state, attempts, next_at, error`

func scanOrder(r scanner) (CertOrder, error) {
	var o CertOrder
	var started string
	err := r.Scan(&o.Account, &o.Name, &o.Site, &o.Names, &o.Email, &o.KeyLen, &o.State, &o.Attempts, &o.NextAt, &o.Error, &started)
	o.Started, _ = time.Parse(time.RFC3339, started)
	return o, err
}

// StartCertOrder records a new order and shows its certificate as being issued. An
// order of the same name that is still pending is ErrExists; a finished one is replaced
// (a renewal or a retry by the customer).
func (s *Store) StartCertOrder(ctx context.Context, o CertOrder) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM cert_orders WHERE account = ? AND name = ?`, o.Account, o.Name).Scan(&state)
	if err == nil && state == "pending" {
		return ErrExists
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	ts := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO cert_orders(`+orderCols+`, started_at, updated_at)
		VALUES (?,?,?,?,?,?,'pending',0,?, '', ?, ?)
		ON CONFLICT(account, name) DO UPDATE SET site=excluded.site, names=excluded.names, email=excluded.email,
		keylen=excluded.keylen, state='pending', attempts=0, next_at=excluded.next_at, error='',
		started_at=excluded.started_at, updated_at=excluded.updated_at`,
		o.Account, o.Name, o.Site, o.Names, o.Email, o.KeyLen, o.NextAt, ts, ts); err != nil {
		return err
	}
	// a renewal keeps the certificate in use as it is until the new one arrives
	if _, err := tx.ExecContext(ctx, `INSERT INTO certificates(account, name, kind, names, letsencrypt, le_state)
		VALUES (?,?,'ssl_selfsigned',?,1,'processing')
		ON CONFLICT(account, name) DO UPDATE SET letsencrypt=1,
		le_state=CASE WHEN certificates.kind='ssl_existing' THEN certificates.le_state ELSE 'processing' END`,
		o.Account, o.Name, o.Names); err != nil {
		return err
	}
	return tx.Commit()
}

// DueCertOrders returns pending orders whose time has come, oldest first.
func (s *Store) DueCertOrders(ctx context.Context, at time.Time, limit int) ([]CertOrder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+orderCols+`, started_at FROM cert_orders
		WHERE state = 'pending' AND next_at <= ? ORDER BY next_at, account, name LIMIT ?`, at.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CertOrder
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// CertOrder returns one order.
func (s *Store) CertOrder(ctx context.Context, account, name string) (CertOrder, error) {
	o, err := scanOrder(s.db.QueryRowContext(ctx, `SELECT `+orderCols+`, started_at FROM cert_orders
		WHERE account = ? AND name = ?`, account, name))
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrNotFound
	}
	return o, err
}

// RetryCertOrder keeps an order pending until next, noting why it is not done.
func (s *Store) RetryCertOrder(ctx context.Context, o CertOrder, next time.Time, attempted bool, why string) error {
	inc := 0
	if attempted {
		inc = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE cert_orders SET attempts = attempts + ?, next_at = ?, error = ?,
		updated_at = ? WHERE account = ? AND name = ? AND state = 'pending'`,
		inc, next.Unix(), why, now(), o.Account, o.Name)
	return err
}

// FailCertOrder ends an order without a certificate: the certificate row shows it as
// failed unless it holds an issued certificate (a failed renewal keeps the old one).
func (s *Store) FailCertOrder(ctx context.Context, o CertOrder, attempted bool, why string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	inc := 0
	if attempted {
		inc = 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cert_orders SET state = 'failed', attempts = attempts + ?, error = ?,
		updated_at = ? WHERE account = ? AND name = ?`, inc, why, now(), o.Account, o.Name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE certificates SET le_state = 'failed'
		WHERE account = ? AND name = ? AND kind <> 'ssl_existing'`, o.Account, o.Name); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishCertOrder records the issued certificate.
func (s *Store) FinishCertOrder(ctx context.Context, o CertOrder, names string, notAfter time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE cert_orders SET state = 'issued', attempts = attempts + 1, error = '',
		updated_at = ? WHERE account = ? AND name = ?`, now(), o.Account, o.Name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO certificates(account, name, kind, names, not_after, letsencrypt, le_state)
		VALUES (?,?,'ssl_existing',?,?,1,'issued') ON CONFLICT(account, name) DO UPDATE SET kind='ssl_existing',
		names=excluded.names, not_after=excluded.not_after, letsencrypt=1, le_state='issued'`,
		o.Account, o.Name, names, notAfter.UTC().Format("2006-01-02")); err != nil {
		return err
	}
	return tx.Commit()
}

// RenewableCertificates: issued Let's Encrypt certificates ending before until that
// have no pending order, and whose last renewal did not fail after failedBefore (a
// failed renewal is not repeated at once: the CA counts failures).
func (s *Store) RenewableCertificates(ctx context.Context, until, failedBefore time.Time) ([]Certificate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.account, c.name, c.kind, c.names, c.not_after, c.letsencrypt, c.le_state
		FROM certificates c LEFT JOIN cert_orders o ON o.account = c.account AND o.name = c.name
		WHERE c.letsencrypt = 1 AND c.kind = 'ssl_existing' AND c.not_after <> '' AND c.not_after < ?
		AND (o.state IS NULL OR o.state = 'issued' OR (o.state = 'failed' AND o.updated_at < ?))
		ORDER BY c.not_after`, until.UTC().Format("2006-01-02"), failedBefore.UTC().Format(time.RFC3339))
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

// RetryingCertOrders: the account's pending orders that have failed at least once (the
// panel shows them as "has error" while it keeps trying).
func (s *Store) RetryingCertOrders(ctx context.Context, account string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM cert_orders WHERE account = ? AND state = 'pending'
		AND error <> ''`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// DeleteCertificate removes a certificate's record and its Let's Encrypt order.
func (s *Store) DeleteCertificate(ctx context.Context, account, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM certificates WHERE account = ? AND name = ?`,
		`DELETE FROM cert_orders WHERE account = ? AND name = ?`} {
		if _, err := tx.ExecContext(ctx, q, account, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}
