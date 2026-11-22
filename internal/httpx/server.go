package httpx

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/billing"
	"github.com/liuguilai/ziwei/internal/config"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/files"
	"github.com/liuguilai/ziwei/internal/jobs"
	"github.com/liuguilai/ziwei/internal/joint"
	"github.com/liuguilai/ziwei/internal/version"
)

//go:embed seo/*.html
var seoFS embed.FS

type Mail struct {
	To, Subject, Body string
	At                time.Time
}

type Mailbox struct {
	mu    sync.Mutex
	Items []Mail
}

func (m *Mailbox) Send(_ interface{ Done() <-chan struct{} }, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Items = append(m.Items, Mail{To: to, Subject: subject, Body: body, At: time.Now().UTC()})
	slog.Info("transactional mail", "to", to, "subject", subject)
	return nil
}

func (m *Mailbox) SendCtx(to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Items = append(m.Items, Mail{To: to, Subject: subject, Body: body, At: time.Now().UTC()})
	slog.Info("transactional mail", "to", to, "subject", subject)
	return nil
}

func (m *Mailbox) Snapshot() []Mail {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Mail, len(m.Items))
	copy(out, m.Items)
	return out
}

type Server struct {
	Cfg      config.Config
	DB       *db.DB
	Sessions *scs.SessionManager
	Engine   *engine.Pool
	Jobs     *jobs.Queue
	Billing  *billing.Service
	AI       *ai.Orchestrator
	Files    *files.Store
	Joint    *joint.Service
	Mail     *Mailbox
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.Sessions.LoadAndSave)
	r.Use(s.security)
	r.Get("/api/health", s.health)
	r.Get("/api/auth/csrf", s.csrfToken)
	r.Post("/api/auth/register", s.register)
	r.Post("/api/auth/login", s.login)
	r.Post("/api/auth/logout", s.logout)
	r.Get("/api/auth/me", s.me)
	r.Post("/api/auth/verify", s.verifyEmail)
	r.Post("/api/auth/forgot", s.forgot)
	r.Post("/api/auth/reset", s.resetPassword)
	r.Post("/api/auth/totp/setup", s.totpSetup)
	r.Post("/api/auth/totp/enable", s.totpEnable)
	r.Post("/api/auth/totp", s.totpLogin)
	r.Post("/api/charts/preview", s.previewChart)
	r.Post("/api/charts/commit", s.commitChart)
	r.Get("/api/charts", s.listCharts)
	r.Get("/api/charts/{id}", s.getChart)
	r.Post("/api/checkout/explore", s.checkout)
	r.Post("/api/checkout/stub-confirm", s.stubConfirm)
	r.Post("/api/webhooks/payment", s.paymentWebhook)
	r.Get("/api/entitlements", s.listEntitlements)
	r.Get("/api/entitlements/{id}", s.getEntitlement)
	r.Post("/api/entitlements/{id}/refund", s.refund)
	r.Post("/api/reports/generate", s.generateReport)
	r.Get("/api/reports/{id}", s.getReport)
	r.Get("/api/jobs/{id}", s.getJob)
	r.Get("/api/jobs/{id}/events", s.jobEvents)
	r.Post("/api/ask/light", s.askLight)
	r.Post("/api/ask/deep", s.askDeep)
	r.Post("/api/ask/weekly", s.askWeekly)
	r.Post("/api/corrections", s.correct)
	r.Post("/api/compare", s.compare)
	r.Post("/api/memories", s.addMemory)
	r.Get("/api/memories", s.listMemories)
	r.Delete("/api/memories/{id}", s.deleteMemory)
	r.Post("/api/joint/open", s.jointOpen)
	r.Post("/api/joint/accept", s.jointAccept)
	r.Post("/api/joint/free", s.jointFree)
	r.Post("/api/joint/deep", s.jointDeep)
	r.Post("/api/share/revoke", s.shareRevoke)
	r.Get("/api/joint/{id}", s.jointGet)
	r.Post("/api/pdf", s.enqueuePDF)
	r.Get("/s/{token}", s.shortLink)
	r.Get("/api/admin/audit", s.adminAudit)
	r.Get("/api/admin/creators/export", s.adminCreators)
	r.Post("/api/admin/creators", s.adminCreateCreator)
	r.Post("/api/ref/{code}", s.touchRef)
	if s.Cfg.Env == "development" {
		r.Get("/api/dev/mailbox", s.devMailbox)
	}
	r.Get("/chart-engine.js", s.engineJS)
	r.Get("/guides/{slug}", s.seoPage)
	r.Get("/guides", s.seoIndex)
	r.NotFound(s.frontend)
	return r
}

func (s *Server) security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if s.Sessions.GetString(r.Context(), "csrf") == "" {
			buf := make([]byte, 18)
			_, _ = rand.Read(buf)
			s.Sessions.Put(r.Context(), "csrf", hex.EncodeToString(buf))
		}
		if !safeMethod(r.Method) && r.URL.Path != "/api/webhooks/payment" {
			if subtleMismatch(r.Header.Get("X-CSRF-Token"), s.Sessions.GetString(r.Context(), "csrf")) {
				writeErr(w, http.StatusForbidden, "csrf", "缺少或無效的 CSRF 令牌")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || !sameHost(u.Host, r.Host) {
					writeErr(w, http.StatusForbidden, "origin", "來源站點不符")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sameHost(originHost, reqHost string) bool {
	return strings.EqualFold(originHost, reqHost)
}

func subtleMismatch(got, want string) bool {
	if len(got) != len(want) || want == "" {
		return true
	}
	return hmac.New(sha256.New, []byte("csrf")).Sum(nil) != nil && !hmac.Equal([]byte(got), []byte(want))
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	var n int
	err := s.DB.Read().QueryRowContext(r.Context(), `SELECT 1`).Scan(&n)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": err == nil && n == 1, "version": version.App, "engine": version.EngineName, "time": time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"csrf": s.Sessions.GetString(r.Context(), "csrf")})
}

func (s *Server) engineJS(w http.ResponseWriter, r *http.Request) {
	b, err := engine.BundleJS()
	if err != nil {
		http.Error(w, "engine missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(b)
}

func (s *Server) seoPage(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if strings.Contains(slug, "..") || strings.Contains(slug, "/") {
		http.NotFound(w, r)
		return
	}
	b, err := seoFS.ReadFile("seo/" + slug + ".html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *Server) seoIndex(w http.ResponseWriter, r *http.Request) {
	entries, _ := fs.ReadDir(seoFS, "seo")
	var links []string
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".html")
		links = append(links, `<li><a href="/guides/`+name+`">`+name+`</a></li>`)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"zh-Hant\"><meta charset=\"utf-8\"><title>星敘導讀</title><body><h1>星敘導讀</h1><ul>"+strings.Join(links, "")+"</ul><p>傳統文化敘事，不是科學預測。</p></body></html>")
}

func (s *Server) frontend(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "not_found", "沒有這個介面")
		return
	}
	dist := "web/dist"
	if r.URL.Path != "/" {
		p := dist + r.URL.Path
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			http.ServeFile(w, r, p)
			return
		}
	}
	index := dist + "/index.html"
	if _, err := os.Stat(index); err == nil {
		http.ServeFile(w, r, index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, fallbackHTML)
}

func (s *Server) uid(r *http.Request) string {
	return s.Sessions.GetString(r.Context(), "user_id")
}

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := s.uid(r)
	if id == "" {
		writeErr(w, http.StatusUnauthorized, "auth", "請先登入")
		return "", false
	}
	if s.Cfg.RequireEmailVerify {
		var verified int
		_ = s.DB.Read().QueryRowContext(r.Context(), `SELECT email_verified FROM users WHERE id = ?`, id).Scan(&verified)
		if verified != 1 {
			writeErr(w, http.StatusForbidden, "verify", "請先驗證電郵")
			return "", false
		}
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func sign(secret, payload string) string {
	m := hmac.New(sha256.New, []byte(secret))
	_, _ = m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

const fallbackHTML = `<!doctype html><html lang="zh-Hant"><meta charset="utf-8"><title>星敘 Ziwei AI</title>
<body style="font-family:serif;max-width:40rem;margin:2rem auto;line-height:1.6">
<h1>星敘 Ziwei AI</h1>
<p>你的紫微命盤，讀得懂、問得下去、一起聊得起來。</p>
<p>前端尚未建置。請在 web 目錄執行 npm install 與 npm run build 後重新啟動。API 已經可以由這個行程提供。</p>
<p><a href="/guides">18 頁導讀</a></p>
</body></html>`
