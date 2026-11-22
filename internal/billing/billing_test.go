package billing

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/version"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func TestReserveConsumeReleaseConcurrency(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	svc := &Service{DB: database, Provider: "stub"}
	userID := uuid.NewString()
	entID := uuid.NewString()
	now := db.Now()
	err := database.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(id, email, password_hash, created_at) VALUES(?, ?, 'x', ?)`, userID, userID+"@example.com", now); err != nil {
			return err
		}
		_, err := tx.Exec(`
INSERT INTO entitlements(id, user_id, sku, state, paid_at, window_end, deep_remaining, weekly_remaining, amount_cents, currency, created_at, updated_at)
VALUES(?, ?, ?, 'active', ?, '2099-01-01T00:00:00Z', 8, 4, ?, 'usd', ?, ?)`,
			entID, userID, version.SKUExplore, now, version.ExploreCents, now, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var won []string
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := svc.Reserve(ctx, userID, entID, "deep", 1)
			if err != nil {
				return
			}
			mu.Lock()
			won = append(won, id)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(won) != 8 {
		t.Fatalf("reserved %d, want 8", len(won))
	}
	e, err := svc.Get(ctx, userID, entID)
	if err != nil {
		t.Fatal(err)
	}
	if e.DeepRemaining != 0 {
		t.Fatalf("remaining %d", e.DeepRemaining)
	}

	for _, id := range won[:3] {
		if err := svc.Release(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := svc.Release(ctx, id); err == nil {
			t.Fatal("second release should fail")
		}
	}
	e, err = svc.Get(ctx, userID, entID)
	if err != nil {
		t.Fatal(err)
	}
	if e.DeepRemaining != 3 {
		t.Fatalf("after release remaining %d", e.DeepRemaining)
	}
	for _, id := range won[3:] {
		if err := svc.Consume(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := svc.Consume(ctx, id); err == nil {
			t.Fatal("second consume should fail")
		}
		if err := svc.Release(ctx, id); err == nil {
			t.Fatal("release after consume should fail")
		}
	}
	e, _ = svc.Get(ctx, userID, entID)
	if e.DeepRemaining != 3 {
		t.Fatalf("consume changed remaining to %d", e.DeepRemaining)
	}

	var jointWon int
	var wg2 sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			if _, err := svc.Reserve(ctx, userID, entID, "joint_deep", 1); err == nil {
				mu.Lock()
				jointWon++
				mu.Unlock()
			}
		}()
	}
	wg2.Wait()
	if jointWon != 2 {
		t.Fatalf("joint deep rounds %d, want 2", jointWon)
	}
	if _, err := svc.Reserve(ctx, userID, entID, "joint_deep", 2); err == nil {
		t.Fatal("must not reserve two units at once")
	}
}

func TestRefundReleasesReservation(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	svc := &Service{DB: database, Provider: "stub"}
	userID := uuid.NewString()
	now := db.Now()
	err := database.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO users(id, email, password_hash, created_at) VALUES(?, ?, 'x', ?)`, userID, userID+"@example.com", now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.CreateReserved(ctx, userID, "work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if out.AmountCents != version.ExploreCents {
		t.Fatalf("amount %d", out.AmountCents)
	}
	if err := svc.ApplyPaymentEvent(ctx, PaidEvent{EventKey: "e1", Type: "payment.succeeded", ProviderRef: out.ProviderRef, Secret: "sek", Expected: "sek"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyPaymentEvent(ctx, PaidEvent{EventKey: "e1", Type: "payment.succeeded", ProviderRef: out.ProviderRef, Secret: "sek", Expected: "sek"}); err != nil {
		t.Fatal("idempotent replay")
	}
	id, err := svc.Reserve(ctx, userID, out.EntitlementID, "deep", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Refund(ctx, userID, out.EntitlementID); err != nil {
		t.Fatal(err)
	}
	e, err := svc.Get(ctx, userID, out.EntitlementID)
	if err != nil {
		t.Fatal(err)
	}
	if e.State != "refunded" || e.DeepRemaining != version.DeepQuota {
		t.Fatalf("refund state=%s deep=%d", e.State, e.DeepRemaining)
	}
	if err := svc.Consume(ctx, id); err == nil {
		t.Fatal("consumed a released reservation")
	}
	if _, err := svc.Reserve(ctx, userID, out.EntitlementID, "deep", 1); err == nil {
		t.Fatal("refunded entitlement accepted a new reservation")
	}
	if got := CommissionCents(1490); got != 373 {
		t.Fatalf("commission %d", got)
	}
}
