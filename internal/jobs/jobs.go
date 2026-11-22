package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
)

var ErrStale = errors.New("stale job fencing")

type Job struct {
	ID       string
	Kind     string
	Payload  string
	Fencing  int64
	Attempts int
	LockedBy string
}

type Queue struct {
	DB    *db.DB
	Lease time.Duration
}

func (q *Queue) Enqueue(ctx context.Context, kind, payload string, runAt time.Time) (string, error) {
	id := uuid.NewString()
	now := db.Now()
	if runAt.IsZero() {
		runAt = time.Now().UTC()
	}
	err := q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO jobs(id, kind, state, run_at, payload, fencing, attempts, max_attempts, created_at, updated_at)
VALUES(?, ?, 'queued', ?, ?, 0, 0, 5, ?, ?)`,
			id, kind, runAt.UTC().Format(time.RFC3339Nano), payload, now, now)
		return err
	})
	return id, err
}

// Claim leases one queued job and commits before the caller does any slow work.
func (q *Queue) Claim(ctx context.Context, worker string) (*Job, error) {
	var job *Job
	err := q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		until := now.Add(q.lease())
		stamp := now.Format(time.RFC3339Nano)
		res, err := tx.ExecContext(ctx, `
UPDATE jobs
SET state = 'running', locked_by = ?, lease_until = ?, fencing = fencing + 1,
    attempts = attempts + 1, updated_at = ?
WHERE id = (
  SELECT id FROM jobs
  WHERE state = 'queued' AND run_at <= ?
  ORDER BY run_at, id
  LIMIT 1
)`, worker, until.Format(time.RFC3339Nano), stamp, stamp)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		row := tx.QueryRowContext(ctx, `
SELECT id, kind, payload, fencing, attempts, locked_by
FROM jobs WHERE locked_by = ? AND state = 'running' AND updated_at = ?`, worker, stamp)
		var j Job
		if err := row.Scan(&j.ID, &j.Kind, &j.Payload, &j.Fencing, &j.Attempts, &j.LockedBy); err != nil {
			return err
		}
		job = &j
		return nil
	})
	return job, err
}

func (q *Queue) Heartbeat(ctx context.Context, id string, fencing int64, worker string) error {
	return q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		until := time.Now().UTC().Add(q.lease()).Format(time.RFC3339Nano)
		res, err := tx.ExecContext(ctx, `
UPDATE jobs SET lease_until = ?, updated_at = ?
WHERE id = ? AND state = 'running' AND fencing = ? AND locked_by = ?`,
			until, db.Now(), id, fencing, worker)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStale
		}
		return nil
	})
}

func (q *Queue) Complete(ctx context.Context, id string, fencing int64, worker, result string) error {
	return q.touch(ctx, id, fencing, worker, `
UPDATE jobs SET state = 'completed', result = ?, lease_until = NULL, updated_at = ?
WHERE id = ? AND state = 'running' AND fencing = ? AND locked_by = ?`, result)
}

func (q *Queue) Fail(ctx context.Context, id string, fencing int64, worker, message string) error {
	return q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var attempts, maxAttempts int
		err := tx.QueryRowContext(ctx, `SELECT attempts, max_attempts FROM jobs WHERE id = ? AND fencing = ? AND locked_by = ? AND state = 'running'`,
			id, fencing, worker).Scan(&attempts, &maxAttempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if attempts >= maxAttempts {
			_, err = tx.ExecContext(ctx, `
UPDATE jobs SET state = 'dead', last_error = ?, lease_until = NULL, fencing = fencing + 1, updated_at = ?
WHERE id = ? AND fencing = ? AND locked_by = ? AND state = 'running'`,
				message, now.Format(time.RFC3339Nano), id, fencing, worker)
			return err
		}
		delay := time.Duration(attempts) * 2 * time.Second
		_, err = tx.ExecContext(ctx, `
UPDATE jobs SET state = 'queued', run_at = ?, last_error = ?, locked_by = NULL, lease_until = NULL,
    fencing = fencing + 1, updated_at = ?
WHERE id = ? AND fencing = ? AND locked_by = ? AND state = 'running'`,
			now.Add(delay).Format(time.RFC3339Nano), message, now.Format(time.RFC3339Nano), id, fencing, worker)
		return err
	})
}

func (q *Queue) touch(ctx context.Context, id string, fencing int64, worker, query, extra string) error {
	return q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, extra, db.Now(), id, fencing, worker)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStale
		}
		return nil
	})
}

// RequeueExpired bumps fencing so a crashed worker's later complete is rejected.
func (q *Queue) RequeueExpired(ctx context.Context) (int64, error) {
	var n int64
	err := q.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		res, err := tx.ExecContext(ctx, `
UPDATE jobs
SET state = 'queued', locked_by = NULL, lease_until = NULL, fencing = fencing + 1, updated_at = ?
WHERE state = 'running' AND lease_until IS NOT NULL AND lease_until < ?`, now, now)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

type View struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Fencing  int64  `json:"fencing"`
	Attempts int    `json:"attempts"`
	Result   string `json:"result,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (q *Queue) Get(ctx context.Context, id string) (View, error) {
	var v View
	var result, last sql.NullString
	err := q.DB.Read().QueryRowContext(ctx, `
SELECT id, kind, state, fencing, attempts, result, last_error FROM jobs WHERE id = ?`, id).
		Scan(&v.ID, &v.Kind, &v.State, &v.Fencing, &v.Attempts, &result, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return v, sql.ErrNoRows
	}
	if result.Valid {
		v.Result = result.String
	}
	if last.Valid {
		v.Error = last.String
	}
	return v, err
}

func (q *Queue) lease() time.Duration {
	if q.Lease <= 0 {
		return 30 * time.Second
	}
	return q.Lease
}

// Handler does long work outside a write transaction.
type Handler func(ctx context.Context, job Job) (result string, err error)

func (q *Queue) Run(ctx context.Context, worker string, handlers map[string]Handler) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if _, err := q.RequeueExpired(ctx); err != nil && ctx.Err() == nil {
			// keep serving; the next loop retries
		}
		job, err := q.Claim(ctx, worker)
		if err != nil || job == nil {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			continue
		}
		h := handlers[job.Kind]
		if h == nil {
			_ = q.Fail(ctx, job.ID, job.Fencing, worker, "no handler for "+job.Kind)
			continue
		}
		hbCtx, cancel := context.WithCancel(ctx)
		go func(id string, fencing int64) {
			t := time.NewTicker(q.lease() / 3)
			defer t.Stop()
			for {
				select {
				case <-hbCtx.Done():
					return
				case <-t.C:
					_ = q.Heartbeat(context.Background(), id, fencing, worker)
				}
			}
		}(job.ID, job.Fencing)
		result, herr := h(ctx, *job)
		cancel()
		if ctx.Err() != nil {
			_ = q.Fail(context.Background(), job.ID, job.Fencing, worker, "shutdown")
			return
		}
		if herr != nil {
			_ = q.Fail(context.Background(), job.ID, job.Fencing, worker, herr.Error())
			continue
		}
		if err := q.Complete(context.Background(), job.ID, job.Fencing, worker, result); err != nil && !errors.Is(err, ErrStale) {
			_ = q.Fail(context.Background(), job.ID, job.Fencing, worker, fmt.Sprintf("complete: %v", err))
		}
	}
}
