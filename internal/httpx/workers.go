package httpx

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/jobs"
)

func (s *Server) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{
		"report": s.handleReport,
		"deep":   s.handleAsk,
		"weekly": s.handleAsk,
		"pdf":    s.handlePDF,
		"email":  s.handleEmail,
	}
}

func (s *Server) handleReport(ctx context.Context, job jobs.Job) (string, error) {
	var p jobPayload
	if err := json.Unmarshal([]byte(job.Payload), &p); err != nil {
		return "", err
	}
	var state, packet, scenario, chartID string
	err := s.DB.Read().QueryRowContext(ctx, `
SELECT e.state, c.chart_packet, e.scenario, c.id
FROM entitlements e JOIN charts c ON c.id = e.chart_id
WHERE e.id = ? AND e.user_id = ?`, p.EntitlementID, p.UserID).Scan(&state, &packet, &scenario, &chartID)
	if err != nil {
		return "", err
	}
	if state == "refunded" || state == "canceled" || state == "reserved" {
		return "", fmt.Errorf("entitlement %s", state)
	}
	chart, err := ai.ParseChart(packet)
	if err != nil {
		return "", err
	}
	memories := s.memoryLines(ctx, p.UserID)
	rep, err := s.AI.BuildReport(ctx, chart, scenario, p.Locale, memories)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(rep)
	claims, _ := json.Marshal(rep.Claims)
	id := uuid.NewString()
	err = s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO reports(id, user_id, entitlement_id, chart_id, scenario, locale, body, claims, state, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'ready', ?)`,
			id, p.UserID, p.EntitlementID, chartID, scenario, p.Locale, string(body), string(claims), db.Now())
		return err
	})
	if err != nil {
		return "", err
	}
	out, _ := json.Marshal(map[string]string{"report_id": id})
	return string(out), nil
}

func (s *Server) handleAsk(ctx context.Context, job jobs.Job) (string, error) {
	var p jobPayload
	if err := json.Unmarshal([]byte(job.Payload), &p); err != nil {
		return "", err
	}
	var packet string
	err := s.DB.Read().QueryRowContext(ctx, `SELECT chart_packet FROM charts WHERE id = ? AND user_id = ?`, p.ChartID, p.UserID).Scan(&packet)
	if err != nil {
		_ = s.Billing.Release(ctx, p.ReservationID)
		return "", err
	}
	chart, err := ai.ParseChart(packet)
	if err != nil {
		_ = s.Billing.Release(ctx, p.ReservationID)
		return "", err
	}
	var state string
	_ = s.DB.Read().QueryRowContext(ctx, `SELECT state FROM entitlements WHERE id = ?`, p.EntitlementID).Scan(&state)
	if state != "active" {
		_ = s.Billing.Release(ctx, p.ReservationID)
		return "", fmt.Errorf("entitlement %s", state)
	}
	rep, err := s.AI.BuildReport(ctx, chart, "year", "zh-Hant", s.memoryLines(ctx, p.UserID))
	if err != nil {
		_ = s.Billing.Release(ctx, p.ReservationID)
		return "", err
	}
	claims := ai.ValidateClaims(append(rep.Claims, ai.Claim{Text: "你問的是：" + p.Question, Layer: "user_fact"}), chart.StarSet())
	raw, _ := json.Marshal(claims)
	err = s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE quota_reservations SET state = 'consumed', updated_at = ? WHERE id = ? AND state = 'reserved'`, db.Now(), p.ReservationID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return fmt.Errorf("reservation not open")
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO asks(id, user_id, chart_id, entitlement_id, kind, question, answer, claims, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`, uuid.NewString(), p.UserID, p.ChartID, p.EntitlementID, job.Kind, p.Question, string(raw), string(raw), db.Now())
		return err
	})
	if err != nil {
		_ = s.Billing.Release(ctx, p.ReservationID)
		return "", err
	}
	return string(raw), nil
}

func (s *Server) handlePDF(ctx context.Context, job jobs.Job) (string, error) {
	var p jobPayload
	if err := json.Unmarshal([]byte(job.Payload), &p); err != nil {
		return "", err
	}
	var body, userID, entID, chartID, locale string
	err := s.DB.Read().QueryRowContext(ctx, `SELECT body, user_id, entitlement_id, chart_id, locale FROM reports WHERE id = ?`, p.ReportID).Scan(&body, &userID, &entID, &chartID, &locale)
	if err != nil {
		return "", err
	}
	if userID != p.UserID {
		return "", fmt.Errorf("report owner mismatch")
	}
	var state string
	_ = s.DB.Read().QueryRowContext(ctx, `SELECT state FROM entitlements WHERE id = ?`, entID).Scan(&state)
	if state == "refunded" || state == "reserved" || state == "canceled" {
		return "", fmt.Errorf("pdf not allowed")
	}
	var packet string
	if err := s.DB.Read().QueryRowContext(ctx, `SELECT chart_packet FROM charts WHERE id = ?`, chartID).Scan(&packet); err != nil {
		return "", err
	}
	var rep ai.Report
	if err := json.Unmarshal([]byte(body), &rep); err != nil {
		return "", err
	}
	chart, err := ai.ParseChart(packet)
	if err != nil {
		return "", err
	}
	bin, err := reportToPDF(locale, rep, chart)
	if err != nil {
		return "", err
	}
	objID := uuid.NewString()
	rel, sum, err := s.Files.Put("pdf", objID, bin)
	if err != nil {
		return "", err
	}
	token := randomToken()
	exp := time.Now().UTC().Add(7 * 24 * time.Hour).Format(time.RFC3339Nano)
	err = s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO objects(id, user_id, kind, path, sha256, bytes, entitlement_id, report_id, created_at)
VALUES(?, ?, 'pdf', ?, ?, ?, ?, ?, ?)`, objID, userID, rel, sum, len(bin), entID, p.ReportID, db.Now()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
INSERT INTO short_links(token, object_id, user_id, epoch, expires_at, revoked, created_at)
VALUES(?, ?, ?, 1, ?, 0, ?)`, token, objID, userID, exp, db.Now())
		return err
	})
	if err != nil {
		return "", err
	}
	out, _ := json.Marshal(map[string]string{"url": "/s/" + token, "object_id": objID})
	return string(out), nil
}

func (s *Server) handleEmail(ctx context.Context, job jobs.Job) (string, error) {
	var payload struct {
		Template      string `json:"template"`
		EntitlementID string `json:"entitlement_id"`
	}
	if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
		return "", err
	}
	var email string
	err := s.DB.Read().QueryRowContext(ctx, `
SELECT u.email FROM entitlements e JOIN users u ON u.id = e.user_id WHERE e.id = ?`, payload.EntitlementID).Scan(&email)
	if err != nil {
		return "", err
	}
	if err := s.Mail.SendCtx(email, "星敘探索包已開通", "你的一次付費窗已開始。這封信由本地郵件樁記錄，沒有連接外部郵箱。"); err != nil {
		return "", err
	}
	return `{"sent":true}`, nil
}

func (s *Server) memoryLines(ctx context.Context, userID string) []string {
	rows, err := s.DB.Read().QueryContext(ctx, `SELECT item FROM memories WHERE user_id = ? AND deleted_at IS NULL`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err == nil {
			out = append(out, item)
		}
	}
	return out
}
