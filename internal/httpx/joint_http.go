package httpx

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/db"
)

func (s *Server) jointOpen(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		EntitlementID string `json:"entitlement_id"`
	}
	_ = readJSON(r, &body)
	ws, err := s.Joint.Open(r.Context(), uid, body.EntitlementID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "joint", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"workspace":   ws,
		"invite_path": "/joint/accept?token=" + ws.InviteToken,
		"notice":      "對方要獨立同意並自行起盤。未接受就沒有對方檔案。",
	})
}

func (s *Server) jointAccept(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Token   string `json:"token"`
		ChartID string `json:"chart_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取邀請")
		return
	}
	if _, err := s.loadOwnChart(r, uid, body.ChartID); err != nil {
		writeErr(w, http.StatusForbidden, "chart", "請先保存自己的命盤")
		return
	}
	if err := s.Joint.Accept(r.Context(), body.Token, uid, body.ChartID); err != nil {
		writeErr(w, http.StatusBadRequest, "joint", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) jointFree(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		WorkspaceID string `json:"workspace_id"`
		Note        string `json:"note"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取共讀")
		return
	}
	text := "三個免費共讀點之一：各自如何表達，以及希望對方理解什麼。不是代言未參與者。"
	if body.Note != "" {
		if clean, ok2 := ai.Sanitize(body.Note); ok2 {
			text += " 你補充的是：" + clean
		}
	}
	if err := s.Joint.FreePoint(r.Context(), uid, body.WorkspaceID, text); err != nil {
		writeErr(w, http.StatusConflict, "joint", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"body": text, "layer": "tradition"})
}

func (s *Server) jointDeep(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		WorkspaceID   string `json:"workspace_id"`
		EntitlementID string `json:"entitlement_id"`
		ChartID       string `json:"chart_id"`
		Question      string `json:"question"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取深共讀")
		return
	}
	resID, err := s.Billing.Reserve(r.Context(), uid, body.EntitlementID, "joint_deep", 1)
	if err != nil {
		writeErr(w, http.StatusConflict, "quota", "深共讀每次只扣 1 次深問，且最多兩輪")
		return
	}
	packet, err := s.loadOwnChart(r, uid, body.ChartID)
	if err != nil {
		_ = s.Billing.Release(r.Context(), resID)
		writeErr(w, http.StatusBadRequest, "chart", "找不到命盤")
		return
	}
	chart, _ := ai.ParseChart(packet)
	claims := ai.LightAnswer(chart, body.Question)
	rawb, _ := json.Marshal(claims)
	raw := string(rawb)
	if err := s.Billing.Consume(r.Context(), resID); err != nil {
		_ = s.Billing.Release(r.Context(), resID)
		writeErr(w, http.StatusConflict, "quota", "無法確認這一次深共讀")
		return
	}
	if err := s.Joint.RecordDeep(r.Context(), uid, body.WorkspaceID, raw); err != nil {
		writeErr(w, http.StatusConflict, "joint", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"claims": claims, "units": 1, "notice": "這一輪只扣 1 次深問。"})
}

func (s *Server) shareRevoke(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取撤回")
		return
	}
	epoch, err := s.Joint.Revoke(r.Context(), uid, body.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "revoke", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"epoch": epoch, "notice": "舊短鏈失效。已下載與截圖無法收回。你自己的已購閱讀還在。"})
}

func (s *Server) jointGet(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	raw, err := s.Joint.Visible(r.Context(), uid, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "joint", "找不到共讀或你還沒有同意")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(raw)
}

func (s *Server) touchRef(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	var id string
	if err := s.DB.Read().QueryRowContext(r.Context(), `SELECT id FROM creators WHERE code = ?`, code).Scan(&id); err != nil {
		writeErr(w, http.StatusNotFound, "creator", "找不到創作者")
		return
	}
	s.Sessions.Put(r.Context(), "creator_code", code)
	_ = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `INSERT INTO ref_touches(id, session_key, creator_code, touched_at) VALUES(?, ?, ?, ?)`,
			uuid.NewString(), s.Sessions.Token(r.Context()), code, db.Now())
		return err
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "window_days": 30})
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	id, ok := s.requireUser(w, r)
	if !ok {
		return false
	}
	var role string
	var totp int
	_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT role, totp_enabled FROM users WHERE id = ?`, id).Scan(&role, &totp)
	if role != "admin" {
		writeErr(w, http.StatusForbidden, "admin", "需要管理員")
		return false
	}
	if totp == 1 && s.Sessions.GetString(r.Context(), "role") != "admin" {
		writeErr(w, http.StatusForbidden, "totp", "需要完成 TOTP")
		return false
	}
	return true
}

func (s *Server) adminAudit(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	rows, err := s.DB.Read().QueryContext(r.Context(), `SELECT action, entity, entity_id, detail, created_at FROM audit_log ORDER BY created_at DESC LIMIT 100`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法讀取審計")
		return
	}
	defer rows.Close()
	var items []map[string]string
	for rows.Next() {
		var a, e, id, d, at string
		_ = rows.Scan(&a, &e, &id, &d, &at)
		items = append(items, map[string]string{"action": a, "entity": e, "entity_id": id, "detail": d, "created_at": at})
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit": items})
}

func (s *Server) adminCreateCreator(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Name string `json:"name"`
		Code string `json:"code"`
	}
	if err := readJSON(r, &body); err != nil || body.Code == "" {
		writeErr(w, http.StatusBadRequest, "json", "需要創作者代號")
		return
	}
	_, err := s.DB.Write().ExecContext(r.Context(), `INSERT INTO creators(id, name, code, created_at) VALUES(?, ?, ?, ?)`,
		uuid.NewString(), body.Name, body.Code, db.Now())
	if err != nil {
		writeErr(w, http.StatusConflict, "creator", "無法建立")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (s *Server) adminCreators(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	rows, err := s.DB.Read().QueryContext(r.Context(), `
SELECT c.code, a.entitlement_id, a.net_cents, a.commission_cents, a.state, e.paid_at, e.state
FROM attributions a
LEFT JOIN creators c ON c.id = a.creator_id
LEFT JOIN entitlements e ON e.id = a.entitlement_id`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法匯出")
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"creator_code", "entitlement_id", "net_cents", "commission_cents", "attribution_state", "paid_at", "entitlement_state", "note"})
	for rows.Next() {
		var code, ent, state, entState string
		var net, commission int64
		var paid sql.NullString
		_ = rows.Scan(&code, &ent, &net, &commission, &state, &paid, &entState)
		note := "人工結算。退款窗後才可付。不做 Connect 自動打款。"
		if entState == "refunded" {
			note = "已退款，佣金應為 0。"
		}
		_ = cw.Write([]string{code, ent, itoa(net), itoa(commission), state, paid.String, entState, note})
	}
	cw.Flush()
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
