package httpx

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type authBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Locale   string `json:"locale"`
	Token    string `json:"token"`
	Code     string `json:"code"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var body authBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取註冊資料")
		return
	}
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	if _, err := mail.ParseAddress(body.Email); err != nil || len(body.Password) < 10 {
		writeErr(w, http.StatusBadRequest, "validation", "需要有效電郵與至少 10 位密碼")
		return
	}
	if body.Locale != "zh-Hans" {
		body.Locale = "zh-Hant"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), s.Cfg.BcryptCost)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash", "無法保存密碼")
		return
	}
	id := uuid.NewString()
	token := randomToken()
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		now := db.Now()
		if _, err := tx.ExecContext(r.Context(), `
INSERT INTO users(id, email, password_hash, role, locale, email_verified, light_remaining, created_at)
VALUES(?, ?, ?, 'user', ?, 0, 3, ?)`, id, body.Email, string(hash), body.Locale, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `
INSERT INTO email_tokens(token, user_id, purpose, expires_at) VALUES(?, ?, 'verify', ?)`,
			token, id, time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "email", "這個電郵無法註冊")
		return
	}
	_ = s.Mail.SendCtx(body.Email, "驗證星敘電郵", s.Cfg.PublicBaseURL+"/verify?token="+token)
	s.Sessions.Put(r.Context(), "user_id", id)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "email": body.Email, "locale": body.Locale, "csrf": s.Sessions.GetString(r.Context(), "csrf")})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body authBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取登入資料")
		return
	}
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	var id, hash, role string
	var totpEnabled int
	var secret sql.NullString
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT id, password_hash, role, totp_enabled, totp_secret FROM users WHERE email = ?`, body.Email).
		Scan(&id, &hash, &role, &totpEnabled, &secret)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.Password)) != nil {
		writeErr(w, http.StatusUnauthorized, "auth", "電郵或密碼不正確")
		return
	}
	if totpEnabled == 1 && role == "admin" {
		s.Sessions.Put(r.Context(), "pending_user_id", id)
		writeJSON(w, http.StatusOK, map[string]any{"totp_required": true, "csrf": s.Sessions.GetString(r.Context(), "csrf")})
		return
	}
	s.Sessions.Put(r.Context(), "user_id", id)
	s.Sessions.Put(r.Context(), "role", role)
	_, _ = s.DB.Write().ExecContext(r.Context(), `INSERT INTO audit_log(id, actor_id, action, entity, entity_id, detail, created_at) VALUES(?, ?, 'auth.login', 'user', ?, '', ?)`,
		uuid.NewString(), id, id, db.Now())
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "role": role, "csrf": s.Sessions.GetString(r.Context(), "csrf")})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	_ = s.Sessions.Destroy(r.Context())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	id := s.uid(r)
	if id == "" {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "csrf": s.Sessions.GetString(r.Context(), "csrf")})
		return
	}
	var email, role, locale string
	var light, verified int
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT email, role, locale, light_remaining, email_verified FROM users WHERE id = ?`, id).
		Scan(&email, &role, &locale, &light, &verified)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "auth", "請先登入")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true, "id": id, "email": email, "role": role, "locale": locale,
		"light_remaining": light, "email_verified": verified == 1, "csrf": s.Sessions.GetString(r.Context(), "csrf"),
	})
}

func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	var body authBody
	if err := readJSON(r, &body); err != nil || body.Token == "" {
		writeErr(w, http.StatusBadRequest, "token", "缺少驗證令牌")
		return
	}
	err := s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		var userID, exp string
		var used sql.NullString
		err := tx.QueryRowContext(r.Context(), `SELECT user_id, expires_at, used_at FROM email_tokens WHERE token = ? AND purpose = 'verify'`, body.Token).Scan(&userID, &exp, &used)
		if err != nil {
			return err
		}
		if used.Valid {
			return nil
		}
		t, err := time.Parse(time.RFC3339Nano, exp)
		if err != nil || time.Now().After(t) {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE users SET email_verified = 1 WHERE id = ?`, userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `UPDATE email_tokens SET used_at = ? WHERE token = ?`, db.Now(), body.Token)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "token", "驗證令牌無效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) forgot(w http.ResponseWriter, r *http.Request) {
	var body authBody
	_ = readJSON(r, &body)
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	var id string
	if err := s.DB.Read().QueryRowContext(r.Context(), `SELECT id FROM users WHERE email = ?`, body.Email).Scan(&id); err == nil {
		token := randomToken()
		_ = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `INSERT INTO email_tokens(token, user_id, purpose, expires_at) VALUES(?, ?, 'reset', ?)`,
				token, id, time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano))
			return err
		})
		_ = s.Mail.SendCtx(body.Email, "重設星敘密碼", s.Cfg.PublicBaseURL+"/reset?token="+token)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	var body authBody
	if err := readJSON(r, &body); err != nil || len(body.Password) < 10 || body.Token == "" {
		writeErr(w, http.StatusBadRequest, "validation", "需要有效令牌與至少 10 位新密碼")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), s.Cfg.BcryptCost)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash", "無法保存密碼")
		return
	}
	err = s.DB.WithWrite(r.Context(), func(tx *sql.Tx) error {
		var userID, exp string
		var used sql.NullString
		if err := tx.QueryRowContext(r.Context(), `SELECT user_id, expires_at, used_at FROM email_tokens WHERE token = ? AND purpose = 'reset'`, body.Token).Scan(&userID, &exp, &used); err != nil {
			return err
		}
		if used.Valid {
			return sql.ErrNoRows
		}
		t, err := time.Parse(time.RFC3339Nano, exp)
		if err != nil || time.Now().After(t) {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `UPDATE email_tokens SET used_at = ? WHERE token = ?`, db.Now(), body.Token)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, "token", "重設令牌無效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var role, email string
	_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT role, email FROM users WHERE id = ?`, id).Scan(&role, &email)
	if role != "admin" {
		writeErr(w, http.StatusForbidden, "admin", "只有管理員可以啟用 TOTP")
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Xingxu", AccountName: email})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "totp", "無法建立驗證器")
		return
	}
	_, err = s.DB.Write().ExecContext(r.Context(), `UPDATE users SET totp_secret = ?, totp_enabled = 0 WHERE id = ?`, key.Secret(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "totp", "無法保存驗證器")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"otpauth": key.URL(), "secret": key.Secret()})
}

func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body authBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "json", "無法讀取驗證碼")
		return
	}
	var secret sql.NullString
	_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT totp_secret FROM users WHERE id = ?`, id).Scan(&secret)
	if !secret.Valid || !totp.Validate(body.Code, secret.String) {
		writeErr(w, http.StatusUnauthorized, "totp", "驗證碼不正確")
		return
	}
	_, err := s.DB.Write().ExecContext(r.Context(), `UPDATE users SET totp_enabled = 1 WHERE id = ?`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "totp", "無法啟用")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) totpLogin(w http.ResponseWriter, r *http.Request) {
	pending := s.Sessions.GetString(r.Context(), "pending_user_id")
	var body authBody
	if err := readJSON(r, &body); err != nil || pending == "" {
		writeErr(w, http.StatusUnauthorized, "totp", "沒有待完成的登入")
		return
	}
	var secret sql.NullString
	var role string
	_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT totp_secret, role FROM users WHERE id = ?`, pending).Scan(&secret, &role)
	if !secret.Valid || !totp.Validate(body.Code, secret.String) {
		writeErr(w, http.StatusUnauthorized, "totp", "驗證碼不正確")
		return
	}
	s.Sessions.Put(r.Context(), "user_id", pending)
	s.Sessions.Put(r.Context(), "role", role)
	s.Sessions.Remove(r.Context(), "pending_user_id")
	_, _ = s.DB.Write().ExecContext(r.Context(), `INSERT INTO audit_log(id, actor_id, action, entity, entity_id, detail, created_at) VALUES(?, ?, 'auth.admin_totp', 'user', ?, '', ?)`,
		uuid.NewString(), pending, pending, db.Now())
	writeJSON(w, http.StatusOK, map[string]any{"id": pending, "role": role})
}

func (s *Server) devMailbox(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Mail.Snapshot())
}

func randomToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
