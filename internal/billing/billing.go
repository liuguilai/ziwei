package billing

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/version"
)

var (
	ErrNotFound = errors.New("not found")
	ErrState    = errors.New("invalid entitlement state")
	ErrQuota    = errors.New("quota exhausted")
	ErrLimit    = errors.New("limit reached")
	ErrAmount   = errors.New("amount is defined by the server sku")
)

type SKU struct {
	Code     string
	Cents    int64
	Currency string
	Deep     int
	Weekly   int
	Hours    int
}

func ExploreSKU() SKU {
	return SKU{Code: version.SKUExplore, Cents: version.ExploreCents, Currency: version.ExploreCurrency, Deep: version.DeepQuota, Weekly: version.WeeklyQuota, Hours: version.WindowHours}
}

type Service struct {
	DB       *db.DB
	Provider string
}

type Entitlement struct {
	ID              string  `json:"id"`
	UserID          string  `json:"user_id"`
	SKU             string  `json:"sku"`
	State           string  `json:"state"`
	PaidAt          *string `json:"paid_at,omitempty"`
	WindowEnd       *string `json:"window_end,omitempty"`
	DeepRemaining   int     `json:"deep_remaining"`
	WeeklyRemaining int     `json:"weekly_remaining"`
	CorrectionUsed  int     `json:"correction_used"`
	CompareCount    int     `json:"compare_count"`
	JointDeepRounds int     `json:"joint_deep_rounds"`
	ChartID         string  `json:"chart_id,omitempty"`
	Scenario        string  `json:"scenario,omitempty"`
	AmountCents     int64   `json:"amount_cents"`
	Currency        string  `json:"currency"`
}

type Checkout struct {
	EntitlementID string `json:"entitlement_id"`
	ProviderRef   string `json:"provider_ref"`
	AmountCents   int64  `json:"amount_cents"`
	Currency      string `json:"currency"`
	SKU           string `json:"sku"`
}

func (s *Service) CreateReserved(ctx context.Context, userID, scenario, chartID, creatorCode string) (Checkout, error) {
	sku := ExploreSKU()
	if scenario != "work" && scenario != "relationship" && scenario != "year" {
		return Checkout{}, fmt.Errorf("scenario must be work, relationship, or year")
	}
	id := uuid.NewString()
	intentID := uuid.NewString()
	ref := "stub_" + id
	now := db.Now()
	err := s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO entitlements(
  id, user_id, sku, state, deep_remaining, weekly_remaining, correction_used, compare_count,
  joint_deep_rounds, version_sig, chart_id, scenario, amount_cents, currency, created_at, updated_at
) VALUES(?, ?, ?, 'reserved', ?, ?, 0, 0, 0, '', ?, ?, ?, ?, ?, ?)`,
			id, userID, sku.Code, sku.Deep, sku.Weekly, chartID, scenario, sku.Cents, sku.Currency, now, now)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO payment_intents(id, entitlement_id, provider, provider_ref, amount_cents, currency, state, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, 'requires_payment', ?, ?)`,
			intentID, id, s.Provider, ref, sku.Cents, sku.Currency, now, now)
		if err != nil {
			return err
		}
		if creatorCode != "" {
			var creatorID string
			err = tx.QueryRowContext(ctx, `SELECT id FROM creators WHERE code = ?`, creatorCode).Scan(&creatorID)
			if err == nil {
				_, err = tx.ExecContext(ctx, `
INSERT INTO attributions(id, entitlement_id, creator_id, touched_at, net_cents, commission_cents, state, created_at)
VALUES(?, ?, ?, ?, 0, 0, 'reserved', ?)`, uuid.NewString(), id, creatorID, now, now)
				if err != nil {
					return err
				}
			}
		}
		return audit(ctx, tx, userID, "checkout.reserved", "entitlement", id, scenario)
	})
	if err != nil {
		return Checkout{}, err
	}
	return Checkout{EntitlementID: id, ProviderRef: ref, AmountCents: sku.Cents, Currency: sku.Currency, SKU: sku.Code}, nil
}

type PaidEvent struct {
	EventKey    string
	Type        string
	ProviderRef string
	Secret      string
	Expected    string
}

func (s *Service) ApplyPaymentEvent(ctx context.Context, ev PaidEvent) error {
	if subtle.ConstantTimeCompare([]byte(ev.Secret), []byte(ev.Expected)) != 1 {
		return fmt.Errorf("invalid webhook secret")
	}
	if ev.EventKey == "" || ev.ProviderRef == "" {
		return fmt.Errorf("event_key and provider_ref are required")
	}
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT id FROM payment_events WHERE event_key = ?`, ev.EventKey).Scan(&existing)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		raw, _ := json.Marshal(ev)
		now := time.Now().UTC()
		_, err = tx.ExecContext(ctx, `INSERT INTO payment_events(id, provider_ref, event_key, payload, created_at) VALUES(?, ?, ?, ?, ?)`,
			uuid.NewString(), ev.ProviderRef, ev.EventKey, string(raw), now.Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		switch ev.Type {
		case "payment.succeeded":
			return s.activate(ctx, tx, ev.ProviderRef, now)
		case "payment.canceled":
			return s.setIntentState(ctx, tx, ev.ProviderRef, "canceled", "reserved")
		case "payment.refunded":
			return s.refundTx(ctx, tx, ev.ProviderRef, now)
		default:
			return fmt.Errorf("unsupported payment event")
		}
	})
}

func (s *Service) activate(ctx context.Context, tx *sql.Tx, providerRef string, now time.Time) error {
	var entID, state string
	err := tx.QueryRowContext(ctx, `
SELECT e.id, e.state FROM entitlements e
JOIN payment_intents p ON p.entitlement_id = e.id
WHERE p.provider_ref = ?`, providerRef).Scan(&entID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if state == "active" || state == "expired" || state == "refunded" {
		_, _ = tx.ExecContext(ctx, `UPDATE payment_intents SET state = 'paid', updated_at = ? WHERE provider_ref = ?`, db.Now(), providerRef)
		return nil
	}
	if state != "reserved" {
		return ErrState
	}
	end := now.Add(time.Duration(version.WindowHours) * time.Hour)
	_, err = tx.ExecContext(ctx, `
UPDATE entitlements SET state = 'active', paid_at = ?, window_end = ?, updated_at = ?
WHERE id = ? AND state = 'reserved'`,
		now.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), entID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE payment_intents SET state = 'paid', updated_at = ? WHERE provider_ref = ?`, now.Format(time.RFC3339Nano), providerRef)
	if err != nil {
		return err
	}
	net := int64(version.ExploreCents)
	_, err = tx.ExecContext(ctx, `
UPDATE attributions SET net_cents = ?, commission_cents = ?, state = 'refund_window'
WHERE entitlement_id = ? AND state = 'reserved'`, net, CommissionCents(net), entID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO jobs(id, kind, state, run_at, payload, fencing, attempts, max_attempts, created_at, updated_at)
VALUES(?, 'email', 'queued', ?, ?, 0, 0, 5, ?, ?)`,
		uuid.NewString(), now.Format(time.RFC3339Nano), fmt.Sprintf(`{"template":"paid","entitlement_id":"%s"}`, entID),
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	return audit(ctx, tx, "", "entitlement.activated", "entitlement", entID, providerRef)
}

func (s *Service) setIntentState(ctx context.Context, tx *sql.Tx, providerRef, entState, from string) error {
	var entID string
	err := tx.QueryRowContext(ctx, `
SELECT e.id FROM entitlements e JOIN payment_intents p ON p.entitlement_id = e.id
WHERE p.provider_ref = ? AND e.state = ?`, providerRef, from).Scan(&entID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := db.Now()
	_, err = tx.ExecContext(ctx, `UPDATE entitlements SET state = ?, updated_at = ? WHERE id = ? AND state = ?`, entState, now, entID, from)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE payment_intents SET state = ?, updated_at = ? WHERE provider_ref = ?`, entState, now, providerRef)
	return err
}

func (s *Service) Refund(ctx context.Context, userID, entID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var owner, state string
		err := tx.QueryRowContext(ctx, `SELECT user_id, state FROM entitlements WHERE id = ?`, entID).Scan(&owner, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if owner != userID {
			return ErrState
		}
		if state == "refunded" {
			return nil
		}
		if state != "active" && state != "expired" {
			return ErrState
		}
		var paidAt sql.NullString
		_ = tx.QueryRowContext(ctx, `SELECT paid_at FROM entitlements WHERE id = ?`, entID).Scan(&paidAt)
		if paidAt.Valid {
			t, err := time.Parse(time.RFC3339Nano, paidAt.String)
			if err == nil && time.Since(t) > time.Duration(version.RefundWindowHours)*time.Hour {
				return fmt.Errorf("refund window of 7 days has passed")
			}
		}
		return s.finishRefund(ctx, tx, entID)
	})
}

func (s *Service) refundTx(ctx context.Context, tx *sql.Tx, providerRef string, now time.Time) error {
	var entID, state string
	err := tx.QueryRowContext(ctx, `
SELECT e.id, e.state FROM entitlements e JOIN payment_intents p ON p.entitlement_id = e.id
WHERE p.provider_ref = ?`, providerRef).Scan(&entID, &state)
	if err != nil {
		return err
	}
	if state == "refunded" {
		return nil
	}
	_, _ = now, state
	return s.finishRefund(ctx, tx, entID)
}

func (s *Service) finishRefund(ctx context.Context, tx *sql.Tx, entID string) error {
	now := db.Now()
	if err := releaseAllReserved(ctx, tx, entID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE entitlements SET state = 'refunded', updated_at = ? WHERE id = ? AND state IN ('active','expired','reserved')`, now, entID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE attributions SET net_cents = 0, commission_cents = 0, state = 'reversed' WHERE entitlement_id = ?`, entID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
UPDATE jobs SET state = 'dead', last_error = 'refunded', fencing = fencing + 1, updated_at = ?
WHERE state = 'queued' AND payload LIKE ?`, now, "%"+entID+"%")
	if err != nil {
		return err
	}
	return audit(ctx, tx, "", "entitlement.refunded", "entitlement", entID, "release unused reservations")
}

func releaseAllReserved(ctx context.Context, tx *sql.Tx, entID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, units FROM quota_reservations WHERE entitlement_id = ? AND state = 'reserved'`, entID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type item struct {
		id, kind string
		units    int
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.kind, &it.units); err != nil {
			return err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if err := giveBack(ctx, tx, entID, it.kind, it.units); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE quota_reservations SET state = 'released', updated_at = ? WHERE id = ? AND state = 'reserved'`, db.Now(), it.id); err != nil {
			return err
		}
	}
	return nil
}

func giveBack(ctx context.Context, tx *sql.Tx, entID, kind string, units int) error {
	col := quotaColumn(kind)
	if col == "deep_remaining" && (kind == "joint_deep" || len(kind) > 10 && kind[:10] == "joint_deep") {
		_, err := tx.ExecContext(ctx, `UPDATE entitlements SET deep_remaining = deep_remaining + ?, joint_deep_rounds = CASE WHEN joint_deep_rounds > 0 THEN joint_deep_rounds - 1 ELSE 0 END, updated_at = ? WHERE id = ?`, units, db.Now(), entID)
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE entitlements SET `+col+` = `+col+` + ?, updated_at = ? WHERE id = ?`, units, db.Now(), entID)
	return err
}

func quotaColumn(kind string) string {
	if len(kind) >= 6 && kind[:6] == "weekly" {
		return "weekly_remaining"
	}
	return "deep_remaining"
}

func (s *Service) Reserve(ctx context.Context, userID, entID, kind string, units int) (string, error) {
	if units != 1 {
		return "", fmt.Errorf("this product reserves one unit at a time")
	}
	id := uuid.NewString()
	err := s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := s.expireIfNeeded(ctx, tx, entID); err != nil {
			return err
		}
		var owner, state string
		var deep, weekly, rounds int
		var window sql.NullString
		err := tx.QueryRowContext(ctx, `
SELECT user_id, state, deep_remaining, weekly_remaining, joint_deep_rounds, window_end
FROM entitlements WHERE id = ?`, entID).Scan(&owner, &state, &deep, &weekly, &rounds, &window)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if owner != userID || state != "active" {
			return ErrState
		}
		col := quotaColumn(kind)
		var remain int
		switch col {
		case "weekly_remaining":
			remain = weekly
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM quota_reservations WHERE entitlement_id = ? AND kind = ? AND state IN ('reserved','consumed')`, entID, kind).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return ErrLimit
			}
		default:
			remain = deep
		}
		if kind == "joint_deep" {
			if rounds >= version.MaxJointDeepRounds {
				return ErrLimit
			}
		}
		if remain < units {
			return ErrQuota
		}
		res, err := tx.ExecContext(ctx, `UPDATE entitlements SET `+col+` = `+col+` - ?, updated_at = ? WHERE id = ? AND state = 'active' AND `+col+` >= ?`,
			units, db.Now(), entID, units)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrQuota
		}
		if kind == "joint_deep" {
			res, err = tx.ExecContext(ctx, `UPDATE entitlements SET joint_deep_rounds = joint_deep_rounds + 1 WHERE id = ? AND joint_deep_rounds < ?`, entID, version.MaxJointDeepRounds)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrLimit
			}
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO quota_reservations(id, entitlement_id, user_id, kind, units, state, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, 'reserved', ?, ?)`, id, entID, userID, kind, units, db.Now(), db.Now())
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) Consume(ctx context.Context, reservationID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE quota_reservations SET state = 'consumed', updated_at = ? WHERE id = ? AND state = 'reserved'`, db.Now(), reservationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrState
		}
		return nil
	})
}

func (s *Service) Release(ctx context.Context, reservationID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var entID, kind, state string
		var units int
		err := tx.QueryRowContext(ctx, `SELECT entitlement_id, kind, units, state FROM quota_reservations WHERE id = ?`, reservationID).Scan(&entID, &kind, &units, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if state != "reserved" {
			return ErrState
		}
		res, err := tx.ExecContext(ctx, `UPDATE quota_reservations SET state = 'released', updated_at = ? WHERE id = ? AND state = 'reserved'`, db.Now(), reservationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrState
		}
		return giveBack(ctx, tx, entID, kind, units)
	})
}

func (s *Service) expireIfNeeded(ctx context.Context, tx *sql.Tx, entID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx, `
UPDATE entitlements SET state = 'expired', updated_at = ?
WHERE id = ? AND state = 'active' AND window_end IS NOT NULL AND window_end < ?`, now, entID, now)
	return err
}

func (s *Service) UseCorrection(ctx context.Context, userID, entID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
UPDATE entitlements SET correction_used = correction_used + 1, updated_at = ?
WHERE id = ? AND user_id = ? AND state IN ('active','expired') AND correction_used < ?`,
			db.Now(), entID, userID, version.MaxCorrections)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrLimit
		}
		return nil
	})
}

func (s *Service) UseCompare(ctx context.Context, userID, entID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
UPDATE entitlements SET compare_count = compare_count + 1, updated_at = ?
WHERE id = ? AND user_id = ? AND state IN ('active','expired') AND compare_count < ?`,
			db.Now(), entID, userID, version.MaxCompares)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrLimit
		}
		return nil
	})
}

func (s *Service) Get(ctx context.Context, userID, entID string) (Entitlement, error) {
	_ = s.DB.WithWrite(ctx, func(tx *sql.Tx) error { return s.expireIfNeeded(ctx, tx, entID) })
	var e Entitlement
	var paid, window, chart, scenario sql.NullString
	err := s.DB.Read().QueryRowContext(ctx, `
SELECT id, user_id, sku, state, paid_at, window_end, deep_remaining, weekly_remaining, correction_used,
       compare_count, joint_deep_rounds, chart_id, scenario, amount_cents, currency
FROM entitlements WHERE id = ? AND user_id = ?`, entID, userID).Scan(
		&e.ID, &e.UserID, &e.SKU, &e.State, &paid, &window, &e.DeepRemaining, &e.WeeklyRemaining,
		&e.CorrectionUsed, &e.CompareCount, &e.JointDeepRounds, &chart, &scenario, &e.AmountCents, &e.Currency)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if paid.Valid {
		e.PaidAt = &paid.String
	}
	if window.Valid {
		e.WindowEnd = &window.String
	}
	if chart.Valid {
		e.ChartID = chart.String
	}
	if scenario.Valid {
		e.Scenario = scenario.String
	}
	return e, err
}

func CommissionCents(net int64) int64 {
	if net <= 0 {
		return 0
	}
	return (net*int64(version.CreatorCommissionBP) + 5000) / 10000
}

func audit(ctx context.Context, tx *sql.Tx, actor, action, entity, id, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_log(id, actor_id, action, entity, entity_id, detail, created_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), actor, action, entity, id, detail, db.Now())
	return err
}

func WeekKey(t time.Time) string {
	y, w := t.UTC().ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w)
}
