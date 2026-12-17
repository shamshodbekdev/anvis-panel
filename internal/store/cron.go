package store

import (
	"context"
	"database/sql"
	"errors"
)

// CronJob is one line of an account's crontab.
type CronJob struct {
	ID                             int64
	Account                        string
	Schedule, Command, Description string
	Active                         bool
}

const cronCols = `id, account, schedule, command, description, active`

func scanCron(row interface{ Scan(...any) error }) (CronJob, error) {
	var j CronJob
	err := row.Scan(&j.ID, &j.Account, &j.Schedule, &j.Command, &j.Description, &j.Active)
	return j, err
}

// CronJobs lists an account's jobs in the order they are written.
func (s *Store) CronJobs(ctx context.Context, account string) ([]CronJob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cronCols+` FROM cron_jobs WHERE account = ? ORDER BY id`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CronJob
	for rows.Next() {
		j, err := scanCron(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// CronJob returns one job.
func (s *Store) CronJob(ctx context.Context, id int64) (CronJob, error) {
	j, err := scanCron(s.db.QueryRowContext(ctx, `SELECT `+cronCols+` FROM cron_jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

// CreateCronJob adds a job and returns it with its id.
func (s *Store) CreateCronJob(ctx context.Context, j CronJob) (CronJob, error) {
	r, err := s.db.ExecContext(ctx, `INSERT INTO cron_jobs(account, schedule, command, description, active) VALUES (?,?,?,?,?)`,
		j.Account, j.Schedule, j.Command, j.Description, b2i(j.Active))
	if err != nil {
		return j, err
	}
	j.ID, err = r.LastInsertId()
	return j, err
}

// UpdateCronJob stores a job's schedule, command, description and state.
func (s *Store) UpdateCronJob(ctx context.Context, j CronJob) error {
	r, err := s.db.ExecContext(ctx, `UPDATE cron_jobs SET schedule = ?, command = ?, description = ?, active = ? WHERE id = ?`,
		j.Schedule, j.Command, j.Description, b2i(j.Active), j.ID)
	return affected(r, err)
}

// DeleteCronJob removes a job.
func (s *Store) DeleteCronJob(ctx context.Context, id int64) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM cron_jobs WHERE id = ?`, id)
	return affected(r, err)
}

// CountCronJobs counts an account's jobs (the plan's limit_scheduler).
func (s *Store) CountCronJobs(ctx context.Context, account string) (int, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM cron_jobs WHERE account = ?`, account)
}
