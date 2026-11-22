package jobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/liuguilai/ziwei/internal/db"
)

func TestLeaseAndFencing(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	q := &Queue{DB: database, Lease: time.Second}
	id, err := q.Enqueue(ctx, "demo", `{"n":1}`, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	job, err := q.Claim(ctx, "worker-a")
	if err != nil || job == nil {
		t.Fatal(err)
	}
	if err := q.Complete(ctx, job.ID, job.Fencing-1, "worker-a", "nope"); err != ErrStale {
		t.Fatalf("stale complete err = %v", err)
	}
	if err := q.Complete(ctx, job.ID, job.Fencing, "worker-a", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	if err := q.Complete(ctx, job.ID, job.Fencing, "worker-a", "again"); err != ErrStale {
		t.Fatalf("second complete err = %v", err)
	}

	id2, err := q.Enqueue(ctx, "demo", `{"n":2}`, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	job, err = q.Claim(ctx, "worker-b")
	if err != nil || job == nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	if err := database.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`, past, job.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	n, err := q.RequeueExpired(ctx)
	if err != nil || n != 1 {
		t.Fatalf("requeued %d err %v", n, err)
	}
	if err := q.Complete(ctx, job.ID, job.Fencing, "worker-b", "late"); err != ErrStale {
		t.Fatalf("expired worker complete err = %v", err)
	}
	again, err := q.Claim(ctx, "worker-c")
	if err != nil || again == nil || again.ID != id2 {
		t.Fatalf("reclaimed %#v err %v", again, err)
	}
	if again.Fencing == job.Fencing {
		t.Fatal("fencing did not advance")
	}
	if err := q.Complete(ctx, again.ID, again.Fencing, "worker-c", "done"); err != nil {
		t.Fatal(err)
	}
	_ = id
}

func TestShortReadDuringLongJob(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	q := &Queue{DB: database, Lease: 5 * time.Second}
	if _, err := q.Enqueue(ctx, "slow", `{}`, time.Now()); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{})
	go q.Run(runCtx, "worker", map[string]Handler{
		"slow": func(ctx context.Context, job Job) (string, error) {
			close(started)
			time.Sleep(400 * time.Millisecond)
			return "ok", nil
		},
	})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
	var n int
	if err := database.Read().QueryRowContext(ctx, `SELECT 1`).Scan(&n); err != nil || n != 1 {
		t.Fatal(err)
	}
}
