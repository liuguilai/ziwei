package httpx

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/billing"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/pdf"
	"github.com/liuguilai/ziwei/internal/version"
)

func (s *Server) checkout(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ChartID     string `json:"chart_id"`
		Scenario    string `json:"scenario"`
		CreatorCode string `json:"creator_code"`
		AmountCents int64  `json:"amount_cents"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取結帳資料")
		return
	}
	if body.AmountCents != 0 && body.AmountCents != version.ExploreCents {
		writeErr(w, http.StatusBadRequest, "amount", "金額以伺服器 SKU 為準，客戶端金額不會被採用")
		return
	}
	var owner string
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT user_id FROM charts WHERE id = ?`, body.ChartID).Scan(&owner)
	if err != nil || owner != uid {
		writeErr(w, http.StatusForbidden, "chart", "只能為自己的伺服器命盤結帳")
		return
	}
	if body.CreatorCode == "" {
		body.CreatorCode = s.Sessions.GetString(r.Context(), "creator_code")
	}
	out, err := s.Billing.CreateReserved(r.Context(), uid, body.Scenario, body.ChartID, body.CreatorCode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "checkout", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"checkout": out,
		"provider": s.Cfg.PaymentProvider,
		"stub":     s.Cfg.PaymentProvider == "stub",
		"notice":   "本程式不會連接真實支付帳戶。本地確認請把 webhook 密鑰送到 /api/webhooks/payment。",
	})
}

func (s *Server) stubConfirm(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.PaymentProvider != "stub" {
		writeErr(w, http.StatusNotFound, "payment", "沒有本地支付樁")
		return
	}
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法確認")
		return
	}
	var ref, owner string
	err := s.DB.Read().QueryRowContext(r.Context(), `
SELECT p.provider_ref, e.user_id FROM payment_intents p JOIN entitlements e ON e.id = p.entitlement_id
WHERE e.id = ?`, body.EntitlementID).Scan(&ref, &owner)
	if err != nil || owner != uid {
		writeErr(w, http.StatusForbidden, "payment", "找不到這筆本地付款")
		return
	}
	err = s.Billing.ApplyPaymentEvent(r.Context(), billing.PaidEvent{
		EventKey: "stub-" + body.EntitlementID, Type: "payment.succeeded", ProviderRef: ref,
		Secret: s.Cfg.PaymentWebhookSecret, Expected: s.Cfg.PaymentWebhookSecret,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "payment", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notice": "這是本地支付樁，沒有扣款。"})
}

func (s *Server) paymentWebhook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventKey    string `json:"event_key"`
		Type        string `json:"type"`
		ProviderRef string `json:"provider_ref"`
		Secret      string `json:"secret"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取支付事件")
		return
	}
	err := s.Billing.ApplyPaymentEvent(r.Context(), billing.PaidEvent{
		EventKey: body.EventKey, Type: body.Type, ProviderRef: body.ProviderRef,
		Secret: body.Secret, Expected: s.Cfg.PaymentWebhookSecret,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "payment", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listEntitlements(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	rows, err := s.DB.Read().QueryContext(r.Context(), `SELECT id FROM entitlements WHERE user_id = ? ORDER BY created_at DESC`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法讀取權益")
		return
	}
	defer rows.Close()
	var items []billing.Entitlement
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			break
		}
		e, err := s.Billing.Get(r.Context(), uid, id)
		if err == nil {
			items = append(items, e)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entitlements": items})
}

func (s *Server) getEntitlement(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	e, err := s.Billing.Get(r.Context(), uid, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "entitlement", "找不到權益")
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) refund(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.Billing.Refund(r.Context(), uid, chi.URLParam(r, "id")); err != nil {
		writeErr(w, http.StatusBadRequest, "refund", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type jobPayload struct {
	UserID        string `json:"user_id"`
	EntitlementID string `json:"entitlement_id"`
	ChartID       string `json:"chart_id"`
	ReservationID string `json:"reservation_id"`
	Scenario      string `json:"scenario"`
	Locale        string `json:"locale"`
	Question      string `json:"question"`
	ReportID      string `json:"report_id"`
	WorkspaceID   string `json:"workspace_id"`
}

func (s *Server) generateReport(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取生成請求")
		return
	}
	e, err := s.Billing.Get(r.Context(), uid, body.EntitlementID)
	if err != nil || (e.State != "active" && e.State != "expired") {
		writeErr(w, http.StatusForbidden, "entitlement", "付費權益尚未生效")
		return
	}
	var locale string
	_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT locale FROM users WHERE id = ?`, uid).Scan(&locale)
	payload, _ := json.Marshal(jobPayload{UserID: uid, EntitlementID: e.ID, ChartID: e.ChartID, Scenario: e.Scenario, Locale: locale})
	var jobID string
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM reports WHERE entitlement_id = ?`, e.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("report already exists")
		}
		var queued int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM jobs WHERE kind = 'report' AND state IN ('queued','running') AND payload LIKE ?`, "%"+e.ID+"%").Scan(&queued); err != nil {
			return err
		}
		if queued > 0 {
			return fmt.Errorf("report already queued")
		}
		id := uuid.NewString()
		now := db.Now()
		_, err := tx.ExecContext(r.Context(), `
INSERT INTO jobs(id, kind, state, run_at, payload, fencing, attempts, max_attempts, created_at, updated_at)
VALUES(?, 'report', 'queued', ?, ?, 0, 0, 5, ?, ?)`, id, now, string(payload), now, now)
		jobID = id
		return err
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "report", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "status": "queued"})
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body, claims, state, scenario string
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT body, claims, state, scenario FROM reports WHERE id = ? AND user_id = ?`, chi.URLParam(r, "id"), uid).Scan(&body, &claims, &state, &scenario)
	if err != nil {
		writeErr(w, http.StatusNotFound, "report", "找不到文稿")
		return
	}
	if !s.reportReadable(r, uid, chi.URLParam(r, "id")) {
		writeErr(w, http.StatusForbidden, "refunded", "退款後已關閉付費雲端閱讀")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": chi.URLParam(r, "id"), "state": state, "scenario": scenario, "body": json.RawMessage(body), "claims": json.RawMessage(claims)})
}

func (s *Server) reportReadable(r *http.Request, userID, reportID string) bool {
	var state string
	err := s.DB.Read().QueryRowContext(r.Context(), `
SELECT e.state FROM reports p JOIN entitlements e ON e.id = p.entitlement_id WHERE p.id = ? AND p.user_id = ?`, reportID, userID).Scan(&state)
	return err == nil && state != "refunded" && state != "reserved" && state != "canceled"
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	v, err := s.Jobs.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "job", "找不到任務")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) jobEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "sse", "不支援串流")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	id := chi.URLParam(r, "id")
	for {
		v, err := s.Jobs.Get(r.Context(), id)
		if err != nil {
			fmt.Fprintf(w, "event: error\ndata: {}\n\n")
			flusher.Flush()
			return
		}
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
		if v.State == "completed" || v.State == "dead" {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(700 * time.Millisecond):
		}
	}
}

func (s *Server) askLight(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ChartID  string `json:"chart_id"`
		Question string `json:"question"`
	}
	if err := readJSON(r, &body); err != nil || body.Question == "" {
		writeErr(w, http.StatusBadRequest, "json", "請寫下問題")
		return
	}
	packet, err := s.loadOwnChart(r, uid, body.ChartID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chart", "找不到命盤")
		return
	}
	chart, _ := ai.ParseChart(packet)
	claims := ai.LightAnswer(chart, body.Question)
	raw, _ := json.Marshal(claims)
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE users SET light_remaining = light_remaining - 1 WHERE id = ? AND light_remaining > 0`, uid)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return billing.ErrQuota
		}
		_, err = tx.ExecContext(r.Context(), `
INSERT INTO asks(id, user_id, chart_id, kind, question, answer, claims, created_at)
VALUES(?, ?, ?, 'light', ?, ?, ?, ?)`, uuid.NewString(), uid, body.ChartID, body.Question, string(raw), string(raw), db.Now())
		return err
	})
	if errors.Is(err, billing.ErrQuota) {
		writeErr(w, http.StatusPaymentRequired, "quota", "三次免費輕問已用完")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法保存輕問")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"claims": claims, "layer_note": "chart | tradition | user_fact | real_world_option"})
}

func (s *Server) askDeep(w http.ResponseWriter, r *http.Request) {
	s.enqueueAsk(w, r, "deep")
}

func (s *Server) askWeekly(w http.ResponseWriter, r *http.Request) {
	s.enqueueAsk(w, r, "weekly")
}

func (s *Server) enqueueAsk(w http.ResponseWriter, r *http.Request, kind string) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
		ChartID       string `json:"chart_id"`
		Question      string `json:"question"`
	}
	if err := readJSON(r, &body); err != nil || body.Question == "" {
		writeErr(w, http.StatusBadRequest, "json", "請寫下問題")
		return
	}
	reserveKind := "deep"
	if kind == "weekly" {
		reserveKind = "weekly:" + billing.WeekKey(time.Now().UTC())
	}
	resID, err := s.Billing.Reserve(r.Context(), uid, body.EntitlementID, reserveKind, 1)
	if err != nil {
		writeErr(w, http.StatusConflict, "quota", err.Error())
		return
	}
	payload, _ := json.Marshal(jobPayload{UserID: uid, EntitlementID: body.EntitlementID, ChartID: body.ChartID, ReservationID: resID, Question: body.Question})
	jobID, err := s.Jobs.Enqueue(r.Context(), kind, string(payload), time.Now())
	if err != nil {
		_ = s.Billing.Release(r.Context(), resID)
		writeErr(w, http.StatusInternalServerError, "job", "無法排程")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "reservation_id": resID, "week_key": billing.WeekKey(time.Now().UTC())})
}

func (s *Server) correct(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
		ChartID       string `json:"chart_id"`
		engine.NormalizeInput
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取修正資料")
		return
	}
	c, err := s.compute(r, body.NormalizeInput)
	if err != nil || c.Packet == "" {
		writeErr(w, http.StatusBadRequest, "chart", "無法重算")
		return
	}
	newID := uuid.NewString()
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `
UPDATE entitlements SET correction_used = correction_used + 1, chart_id = ?, updated_at = ?
WHERE id = ? AND user_id = ? AND state IN ('active','expired') AND correction_used < ?`,
			newID, db.Now(), body.EntitlementID, uid, version.MaxCorrections)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return billing.ErrLimit
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE charts SET superseded_by = ? WHERE id = ? AND user_id = ?`, newID, body.ChartID, uid); err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `
INSERT INTO charts(id, user_id, entitlement_id, role, birth_key_hmac, engine_input, normalization, chart_packet, version_sig, created_at)
VALUES(?, ?, ?, 'correction', ?, ?, ?, ?, ?, ?)`,
			newID, uid, body.EntitlementID, c.Birth, string(c.InputJS), string(c.NormJS), c.Packet, c.Sig, db.Now())
		return err
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "correction", "修正次數已用完或權益不可用")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"chart_id": newID, "version_sig": c.Sig, "authoritative": true, "notice": "舊報告標為輸入已更新，配額沒有重置。"})
}

func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
		BaseChartID   string `json:"base_chart_id"`
		engine.NormalizeInput
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取比較資料")
		return
	}
	c, err := s.compute(r, body.NormalizeInput)
	if err != nil || c.Packet == "" {
		writeErr(w, http.StatusBadRequest, "chart", "無法計算候選盤")
		return
	}
	basePacket, err := s.loadOwnChart(r, uid, body.BaseChartID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chart", "找不到原盤")
		return
	}
	base, _ := ai.ParseChart(basePacket)
	_, baseStars := base.Palace("命宫")
	_, candStars := c.Chart.Palace("命宫")
	diff, _ := json.Marshal(map[string]any{
		"base_ming": baseStars, "candidate_ming": candStars,
		"base_wuxing": base.WuxingJuName, "candidate_wuxing": c.Chart.WuxingJuName,
		"base_hour": base.BirthInfo.Hour, "candidate_hour": c.Chart.BirthInfo.Hour,
		"notice": "比較只並列盤面差異，不挑選比較好聽的結論。",
	})
	candID := uuid.NewString()
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `
UPDATE entitlements SET compare_count = compare_count + 1, updated_at = ?
WHERE id = ? AND user_id = ? AND state IN ('active','expired') AND compare_count < ?`,
			db.Now(), body.EntitlementID, uid, version.MaxCompares)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return billing.ErrLimit
		}
		if _, err := tx.ExecContext(r.Context(), `
INSERT INTO charts(id, user_id, entitlement_id, role, birth_key_hmac, engine_input, normalization, chart_packet, version_sig, created_at)
VALUES(?, ?, ?, 'candidate', ?, ?, ?, ?, ?, ?)`,
			candID, uid, body.EntitlementID, c.Birth, string(c.InputJS), string(c.NormJS), c.Packet, c.Sig, db.Now()); err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `
INSERT INTO comparisons(id, entitlement_id, base_chart_id, candidate_chart_id, diff, created_at)
VALUES(?, ?, ?, ?, ?, ?)`, uuid.NewString(), body.EntitlementID, body.BaseChartID, candID, string(diff), db.Now())
		return err
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "compare", "候選比較已達兩次上限")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidate_chart_id": candID, "diff": json.RawMessage(diff), "authoritative": true})
}

func (s *Server) addMemory(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ChartID string `json:"chart_id"`
		Item    string `json:"item"`
	}
	if err := readJSON(r, &body); err != nil || body.Item == "" {
		writeErr(w, http.StatusBadRequest, "json", "請寫下你確認的事實")
		return
	}
	text, ok2 := ai.Sanitize(body.Item)
	if !ok2 {
		writeErr(w, http.StatusBadRequest, "claim", "這則記憶碰到了星敘不保存的範圍")
		return
	}
	id := uuid.NewString()
	_, err := s.DB.Write().ExecContext(r.Context(), `
INSERT INTO memories(id, user_id, chart_id, item, layer, user_confirmed, source_date) VALUES(?, ?, ?, ?, 'user_fact', 1, ?)`,
		id, uid, body.ChartID, text, db.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法保存")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "layer": "user_fact"})
}

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	rows, err := s.DB.Read().QueryContext(r.Context(), `SELECT id, item, source_date FROM memories WHERE user_id = ? AND deleted_at IS NULL ORDER BY source_date`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法讀取記憶")
		return
	}
	defer rows.Close()
	var items []map[string]string
	for rows.Next() {
		var id, item, at string
		_ = rows.Scan(&id, &item, &at)
		items = append(items, map[string]string{"id": id, "item": item, "source_date": at, "layer": "user_fact"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	_, err := s.DB.Write().ExecContext(r.Context(), `UPDATE memories SET deleted_at = ? WHERE id = ? AND user_id = ?`, db.Now(), chi.URLParam(r, "id"), uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法刪除")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) enqueuePDF(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ReportID string `json:"report_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "請指定文稿")
		return
	}
	if !s.reportReadable(r, uid, body.ReportID) {
		writeErr(w, http.StatusForbidden, "pdf", "目前不能導出這份文稿")
		return
	}
	payload, _ := json.Marshal(jobPayload{UserID: uid, ReportID: body.ReportID})
	jobID, err := s.Jobs.Enqueue(r.Context(), "pdf", string(payload), time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "job", "無法排程 PDF")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
}

func (s *Server) shortLink(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	var objectID, rel, userID string
	var exp string
	var revoked, epoch int
	var ws sql.NullString
	err := s.DB.Read().QueryRowContext(r.Context(), `
SELECT l.object_id, l.user_id, l.expires_at, l.revoked, l.epoch, l.workspace_id, o.path
FROM short_links l JOIN objects o ON o.id = l.object_id
WHERE l.token = ?`, token).Scan(&objectID, &userID, &exp, &revoked, &epoch, &ws, &rel)
	if err != nil || revoked == 1 {
		http.NotFound(w, r)
		return
	}
	t, err := time.Parse(time.RFC3339Nano, exp)
	if err != nil || time.Now().After(t) {
		http.NotFound(w, r)
		return
	}
	if ws.Valid {
		var current int
		if err := s.DB.Read().QueryRowContext(r.Context(), `SELECT epoch FROM joint_workspaces WHERE id = ?`, ws.String).Scan(&current); err != nil || current != epoch {
			http.NotFound(w, r)
			return
		}
	}
	b, err := s.Files.Read(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "attachment; filename=xingxu.pdf")
	_, _ = w.Write(b)
	_ = objectID
	_ = userID
}

func (s *Server) loadOwnChart(r *http.Request, uid, id string) (string, error) {
	var packet string
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT chart_packet FROM charts WHERE id = ? AND user_id = ?`, id, uid).Scan(&packet)
	return packet, err
}

func chartLines(c ai.Chart) []string {
	var lines []string
	lines = append(lines, fmt.Sprintf("五行局 %s · 命主 %s · 身主 %s · %s", c.WuxingJuName, c.MingZhu, c.ShenZhu, c.YinYangGender))
	for _, p := range c.Palaces {
		var stars []string
		for _, st := range p.Stars {
			if st.Type == "major" {
				label := engine.Hant(st.Name)
				if st.BrightnessRaw != "" {
					label += "(" + engine.Hant(st.BrightnessRaw) + ")"
				}
				if st.SiHua != "" {
					label += "化" + engine.Hant(st.SiHua)
				}
				stars = append(stars, label)
			}
		}
		if len(stars) == 0 {
			stars = []string{"無主星"}
		}
		mark := ""
		if p.IsMingGong {
			mark = " 命"
		}
		if p.IsShenGong {
			mark += " 身"
		}
		lines = append(lines, engine.Hant(p.Name)+mark+" "+engine.BranchName(p.Branch)+"："+join(stars))
	}
	return lines
}

func join(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += "、"
		}
		out += s
	}
	return out
}

func reportToPDF(locale string, rep ai.Report, c ai.Chart) ([]byte, error) {
	doc := pdf.Document{Title: rep.Title, Locale: locale, ChartLines: chartLines(c)}
	for _, ch := range append(rep.Chapters, rep.ScenarioNote) {
		lines := []string{}
		for _, claim := range ch.Claims {
			lines = append(lines, "["+claim.Layer+"] "+claim.Text)
		}
		doc.Chapters = append(doc.Chapters, pdf.Chapter{Title: ch.Title, Lines: lines})
	}
	return pdf.Render(doc)
}
