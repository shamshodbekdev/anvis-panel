package store

import (
	"context"
	"database/sql"
	"errors"
)

// GuardSample is one minute of an account's resource use (AnvisGuard, observe mode).
type GuardSample struct {
	Account string
	At      int64 // unix seconds
	CPU     float64
	MemMB   float64
	Procs   int
	IOKBs   float64
	Over    string
}

// AddGuardSamples stores a minute's samples in one transaction.
func (s *Store) AddGuardSamples(ctx context.Context, list []GuardSample) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, g := range list {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO guard_samples(account, at, cpu, mem_mb, procs, io_kbs, over)
			VALUES (?,?,?,?,?,?,?)`, g.Account, g.At, g.CPU, g.MemMB, g.Procs, g.IOKBs, g.Over); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneGuardSamples removes samples older than before (unix seconds).
func (s *Store) PruneGuardSamples(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM guard_samples WHERE at < ?`, before)
	return err
}

// GuardHistory returns an account's samples since a time, oldest first.
func (s *Store) GuardHistory(ctx context.Context, account string, since int64) ([]GuardSample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account, at, cpu, mem_mb, procs, io_kbs, over FROM guard_samples
		WHERE account = ? AND at >= ? ORDER BY at`, account, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GuardSample
	for rows.Next() {
		var g GuardSample
		if err := rows.Scan(&g.Account, &g.At, &g.CPU, &g.MemMB, &g.Procs, &g.IOKBs, &g.Over); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GuardLatest returns an account's newest sample (ErrNotFound: none).
func (s *Store) GuardLatest(ctx context.Context, account string) (GuardSample, error) {
	var g GuardSample
	err := s.db.QueryRowContext(ctx, `SELECT account, at, cpu, mem_mb, procs, io_kbs, over FROM guard_samples
		WHERE account = ? ORDER BY at DESC LIMIT 1`, account).
		Scan(&g.Account, &g.At, &g.CPU, &g.MemMB, &g.Procs, &g.IOKBs, &g.Over)
	if errors.Is(err, sql.ErrNoRows) {
		return g, ErrNotFound
	}
	return g, err
}

// GuardSummary is an account's use over a period.
type GuardSummary struct {
	Latest              GuardSample
	MaxCPU, MaxMemMB    float64
	MaxProcs            int
	MaxIOKBs            float64
	Samples, OverLimits int // minutes sampled, minutes above a limit
}

// GuardSummaries sums every account's samples since a time.
func (s *Store) GuardSummaries(ctx context.Context, since int64) (map[string]GuardSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account, MAX(cpu), MAX(mem_mb), MAX(procs), MAX(io_kbs), COUNT(*),
		SUM(over <> ''), MAX(at) FROM guard_samples WHERE at >= ? GROUP BY account`, since)
	if err != nil {
		return nil, err
	}
	out := map[string]GuardSummary{}
	latest := map[string]int64{}
	for rows.Next() {
		var g GuardSummary
		var name string
		var at int64
		if err := rows.Scan(&name, &g.MaxCPU, &g.MaxMemMB, &g.MaxProcs, &g.MaxIOKBs, &g.Samples, &g.OverLimits, &at); err != nil {
			rows.Close()
			return nil, err
		}
		out[name], latest[name] = g, at
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for name, at := range latest {
		g := out[name]
		if err := s.db.QueryRowContext(ctx, `SELECT account, at, cpu, mem_mb, procs, io_kbs, over FROM guard_samples
			WHERE account = ? AND at = ?`, name, at).Scan(&g.Latest.Account, &g.Latest.At, &g.Latest.CPU,
			&g.Latest.MemMB, &g.Latest.Procs, &g.Latest.IOKBs, &g.Latest.Over); err != nil {
			return nil, err
		}
		out[name] = g
	}
	return out, nil
}
