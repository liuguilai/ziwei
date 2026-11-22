package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/billing"
	"github.com/liuguilai/ziwei/internal/config"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/files"
	"github.com/liuguilai/ziwei/internal/jobs"
	"github.com/liuguilai/ziwei/internal/joint"
)

func TestCoreFlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "xingxu.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	mode, err := ai.ProbeVectorMode(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "atomic" && mode != "deferred" {
		t.Fatalf("vector mode %s", mode)
	}
	pool, err := engine.NewPool(1, 8*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	orch := &ai.Orchestrator{DB: database, Model: ai.StubModel{Delay: 80 * time.Millisecond}, VectorMode: mode}
	if err := orch.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Env: "development", Addr: ":0", DataDir: dir, PublicBaseURL: "http://127.0.0.1",
		SessionKey: "dev-session-key-change-me-32b!", BirthHMACKey: "dev-birth-hmac-key-change-me",
		PaymentWebhookSecret: "dev-payment-webhook-secret", BcryptCost: 4, AIStubDelay: 80 * time.Millisecond,
		PaymentProvider: "stub",
	}
	sessions := scs.New()
	sessions.Store = &db.SessionStore{DB: database}
	sessions.Lifetime = time.Hour
	sessions.Cookie.Name = "xingxu_session"
	sessions.Cookie.HttpOnly = true
	sessions.Cookie.SameSite = http.SameSiteLaxMode
	sessions.Cookie.Path = "/"
	queue := &jobs.Queue{DB: database, Lease: 5 * time.Second}
	srv := &Server{
		Cfg: cfg, DB: database, Sessions: sessions, Engine: pool, Jobs: queue,
		Billing: &billing.Service{DB: database, Provider: "stub"}, AI: orch,
		Files: &files.Store{Root: dir}, Joint: &joint.Service{DB: database}, Mail: &Mailbox{},
	}
	go queue.Run(ctx, "test-worker", srv.Handlers())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 20 * time.Second}

	csrf := getCSRF(t, client, ts.URL)
	var reg struct {
		ID string `json:"id"`
	}
	post(t, client, ts.URL+"/api/auth/register", csrf, map[string]string{"email": "mina@example.com", "password": "correct-horse", "locale": "zh-Hant"}, http.StatusCreated, &reg)
	var committed struct {
		ID string `json:"id"`
	}
	post(t, client, ts.URL+"/api/charts/commit", csrf, map[string]any{
		"calendar": "solar", "year": 1990, "month": 5, "day": 9, "time_mode": "branch", "hour_index": 3,
		"timezone": "Asia/Taipei", "gender": "male", "late_zishi": "next-day", "leap_month": "split",
	}, http.StatusCreated, &committed)
	var checkout struct {
		Checkout billing.Checkout `json:"checkout"`
	}
	post(t, client, ts.URL+"/api/checkout/explore", csrf, map[string]any{"chart_id": committed.ID, "scenario": "work"}, http.StatusCreated, &checkout)
	post(t, client, ts.URL+"/api/webhooks/payment", "", map[string]string{
		"event_key": "evt-1", "type": "payment.succeeded", "provider_ref": checkout.Checkout.ProviderRef, "secret": cfg.PaymentWebhookSecret,
	}, http.StatusOK, nil)
	var gen struct {
		JobID string `json:"job_id"`
	}
	post(t, client, ts.URL+"/api/reports/generate", csrf, map[string]string{"entitlement_id": checkout.Checkout.EntitlementID}, http.StatusAccepted, &gen)
	reportID := waitJob(t, client, ts.URL, csrf, gen.JobID)
	var pdfJob struct {
		JobID string `json:"job_id"`
	}
	post(t, client, ts.URL+"/api/pdf", csrf, map[string]string{"report_id": reportID}, http.StatusAccepted, &pdfJob)
	url := waitJob(t, client, ts.URL, csrf, pdfJob.JobID)
	res, err := client.Get(ts.URL + url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !bytes.HasPrefix(body, []byte("%PDF")) {
		t.Fatalf("pdf status %d prefix %q", res.StatusCode, body[:min(20, len(body))])
	}
	health, err := client.Get(ts.URL + "/api/health")
	if err != nil || health.StatusCode != 200 {
		t.Fatal(err, health)
	}
	seo, err := client.Get(ts.URL + "/guides/true-solar-time")
	if err != nil || seo.StatusCode != 200 {
		t.Fatalf("seo %v %v", seo, err)
	}
}

func getCSRF(t *testing.T, client *http.Client, base string) string {
	t.Helper()
	res, err := client.Get(base + "/api/auth/csrf")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		CSRF string `json:"csrf"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil || body.CSRF == "" {
		t.Fatal(err, body)
	}
	return body.CSRF
}

func post(t *testing.T, client *http.Client, url, csrf string, payload any, want int, dst any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s status %d body %s", url, res.StatusCode, b)
	}
	if dst != nil && len(b) > 0 {
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatal(err, string(b))
		}
	}
}

func waitJob(t *testing.T, client *http.Client, base, csrf, id string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, base+"/api/jobs/"+id, nil)
		req.Header.Set("X-CSRF-Token", csrf)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var view struct {
			State  string `json:"state"`
			Result string `json:"result"`
			Error  string `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&view)
		res.Body.Close()
		if view.State == "completed" {
			var payload map[string]string
			_ = json.Unmarshal([]byte(view.Result), &payload)
			if payload["report_id"] != "" {
				return payload["report_id"]
			}
			if payload["url"] != "" {
				return payload["url"]
			}
			t.Fatalf("job result %s", view.Result)
		}
		if view.State == "dead" {
			t.Fatalf("job dead: %s", view.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("job timeout")
	return ""
}
