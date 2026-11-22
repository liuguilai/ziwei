package httpx

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/version"
)

type chartRequest struct {
	engine.NormalizeInput
	Scenario string `json:"scenario"`
}

type computed struct {
	Norm    engine.NormalizeResult
	Packet  string
	Chart   ai.Chart
	Sig     string
	Birth   string
	InputJS []byte
	NormJS  []byte
}

func (s *Server) compute(r *http.Request, in engine.NormalizeInput) (computed, error) {
	norm, err := s.Engine.Normalize(in)
	if err != nil {
		return computed{}, err
	}
	out := computed{Norm: norm}
	normJS, _ := json.Marshal(norm.Trace)
	inJS, _ := json.Marshal(in)
	out.NormJS = normJS
	out.InputJS = inJS
	out.Birth = sign(s.Cfg.BirthHMACKey, string(inJS)+"|"+string(normJS))
	if norm.Unknown {
		return out, nil
	}
	packet, err := s.Engine.ComputeJSON(r.Context(), engine.ChartInput{
		Year: norm.Year, Month: norm.Month, Day: norm.Day, Hour: norm.Hour, Gender: norm.Gender, LeapMonth: norm.LeapMonth,
	})
	if err != nil {
		return computed{}, err
	}
	chart, err := ai.ParseChart(packet)
	if err != nil {
		return computed{}, err
	}
	out.Packet = packet
	out.Chart = chart
	out.Sig = sign(s.Cfg.BirthHMACKey, version.EngineName+"\n"+version.RulesVersion+"\n"+packet+"\n"+string(normJS))
	return out, nil
}

func (s *Server) previewChart(w http.ResponseWriter, r *http.Request) {
	var body chartRequest
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取出生資料")
		return
	}
	c, err := s.compute(r, body.NormalizeInput)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "chart", err.Error())
		return
	}
	if c.Norm.Unknown {
		writeJSON(w, http.StatusOK, map[string]any{
			"authoritative": false, "server_computed": true, "unknown_time": true,
			"normalization": c.Norm.Trace, "notice": c.Norm.Trace.Notice,
		})
		return
	}
	themes := ai.FreeThemes(c.Chart)
	writeJSON(w, http.StatusOK, map[string]any{
		"authoritative":        false,
		"server_computed":      true,
		"billing":              "preview cannot debit",
		"engine_input":         map[string]any{"year": c.Norm.Year, "month": c.Norm.Month, "day": c.Norm.Day, "hour": c.Norm.Hour, "gender": c.Norm.Gender, "leapMonth": c.Norm.LeapMonth},
		"normalization":        c.Norm.Trace,
		"chart":                json.RawMessage(c.Packet),
		"version_sig":          c.Sig,
		"themes":               themes,
		"free_light_questions": version.FreeLightQuestions,
		"price":                map[string]any{"sku": version.SKUExplore, "cents": version.ExploreCents, "currency": version.ExploreCurrency},
	})
}

func (s *Server) commitChart(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body chartRequest
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取出生資料")
		return
	}
	c, err := s.compute(r, body.NormalizeInput)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "chart", err.Error())
		return
	}
	if c.Norm.Unknown || c.Packet == "" {
		writeErr(w, http.StatusBadRequest, "time", "未知時辰不能保存成一張確定命盤")
		return
	}
	id := uuid.NewString()
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `
INSERT INTO charts(id, user_id, role, birth_key_hmac, engine_input, normalization, chart_packet, version_sig, created_at)
VALUES(?, ?, 'natal', ?, ?, ?, ?, ?, ?)`,
			id, uid, c.Birth, string(c.InputJS), string(c.NormJS), c.Packet, c.Sig, db.Now())
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法保存命盤")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": id, "authoritative": true, "version_sig": c.Sig, "themes": ai.FreeThemes(c.Chart),
		"chart": json.RawMessage(c.Packet), "normalization": c.Norm.Trace,
	})
}

func (s *Server) listCharts(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	rows, err := s.DB.Read().QueryContext(r.Context(), `SELECT id, role, version_sig, created_at, superseded_by FROM charts WHERE user_id = ? ORDER BY created_at DESC`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", "無法讀取命盤")
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, role, sig, created string
		var sup sql.NullString
		if err := rows.Scan(&id, &role, &sig, &created, &sup); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", "無法讀取命盤")
			return
		}
		items = append(items, map[string]any{"id": id, "role": role, "version_sig": sig, "created_at": created, "superseded_by": sup.String})
	}
	writeJSON(w, http.StatusOK, map[string]any{"charts": items})
}

func (s *Server) getChart(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	var packet, norm, sig, role string
	var sup sql.NullString
	err := s.DB.Read().QueryRowContext(r.Context(), `
SELECT chart_packet, normalization, version_sig, role, superseded_by FROM charts WHERE id = ? AND user_id = ?`, id, uid).
		Scan(&packet, &norm, &sig, &role, &sup)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chart", "找不到命盤")
		return
	}
	chart, _ := ai.ParseChart(packet)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "authoritative": true, "role": role, "version_sig": sig, "superseded_by": sup.String,
		"chart": json.RawMessage(packet), "normalization": json.RawMessage(norm), "themes": ai.FreeThemes(chart),
		"as_of": time.Now().UTC().Format(time.RFC3339),
	})
}
