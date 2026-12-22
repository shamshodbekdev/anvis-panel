package store

import (
	"context"
	"database/sql"
	"errors"
)

// AddTraffic adds bytes per server name (a site's name or one of its aliases) to the month
// of the site's account, in one transaction. Names of no site are left out and returned.
func (s *Store) AddTraffic(ctx context.Context, month string, hosts map[string]int64) (unknown []string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for name, b := range hosts {
		if b <= 0 {
			continue
		}
		var acc string
		err := tx.QueryRowContext(ctx, `SELECT account FROM sites WHERE name = ?
			UNION ALL SELECT s.account FROM site_aliases a JOIN sites s ON s.name = a.site WHERE a.name = ?
			LIMIT 1`, name, name).Scan(&acc)
		if errors.Is(err, sql.ErrNoRows) {
			unknown = append(unknown, name)
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic(account, month, bytes) VALUES (?, ?, ?)
			ON CONFLICT(account, month) DO UPDATE SET bytes = bytes + excluded.bytes`, acc, month, b); err != nil {
			return nil, err
		}
	}
	return unknown, tx.Commit()
}

// Traffic is every account's bytes in the month.
func (s *Store) Traffic(ctx context.Context, month string) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account, bytes FROM traffic WHERE month = ?`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var a string
		var b int64
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = b
	}
	return out, rows.Err()
}
