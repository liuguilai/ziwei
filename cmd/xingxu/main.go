package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"database/sql"
	"github.com/alexedwards/scs/v2"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/ai"
	"github.com/liuguilai/ziwei/internal/billing"
	"github.com/liuguilai/ziwei/internal/config"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/files"
	"github.com/liuguilai/ziwei/internal/httpx"
	"github.com/liuguilai/ziwei/internal/jobs"
	"github.com/liuguilai/ziwei/internal/joint"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := runBackup(os.Args[2:]); err != nil {
			slog.Error("backup", "err", err)
			os.Exit(1)
		}
		return
	}
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		slog.Error("data dir", "err", err)
		os.Exit(1)
	}
	database, err := db.Open(filepath.Join(cfg.DataDir, "xingxu.db"))
	if err != nil {
		slog.Error("database", "err", err)
		os.Exit(1)
	}
	defer database.Close()

	mode := cfg.VectorMode
	if mode == "auto" {
		probed, err := ai.ProbeVectorMode(context.Background(), database)
		if err != nil {
			slog.Warn("vector probe", "err", err)
			mode = "deferred"
		} else {
			mode = probed
		}
	}
	slog.Info("vector mode", "mode", mode)

	pool, err := engine.NewPool(cfg.EnginePool, cfg.EngineTimeout)
	if err != nil {
		slog.Error("chart engine", "err", err)
		os.Exit(1)
	}
	model := ai.Completer(ai.StubModel{Delay: cfg.AIStubDelay})
	if os.Getenv("XINGXU_MODEL_PROVIDER") != "" && os.Getenv("XINGXU_MODEL_PROVIDER") != "stub" {
		model = ai.DisabledModel{}
		slog.Warn("external model provider is disabled; using the refusal adapter")
	}
	if os.Getenv("XINGXU_PAYMENT_PROVIDER") != "" && os.Getenv("XINGXU_PAYMENT_PROVIDER") != "stub" {
		slog.Warn("real payment providers are not connected; checkout stays on the stub state machine")
	}
	orch := &ai.Orchestrator{DB: database, Model: model, VectorMode: mode}
	if err := orch.Seed(context.Background()); err != nil {
		slog.Error("knowledge seed", "err", err)
		os.Exit(1)
	}
	if err := ensureAdmin(context.Background(), database, cfg); err != nil {
		slog.Error("admin", "err", err)
		os.Exit(1)
	}

	sessions := scs.New()
	sessions.Store = &db.SessionStore{DB: database}
	sessions.Lifetime = 14 * 24 * time.Hour
	sessions.Cookie.Name = "xingxu_session"
	sessions.Cookie.HttpOnly = true
	sessions.Cookie.SameSite = http.SameSiteLaxMode
	sessions.Cookie.Secure = cfg.CookieSecure
	sessions.Cookie.Path = "/"
	sessions.Cookie.Persist = true

	queue := &jobs.Queue{DB: database, Lease: cfg.JobLease}
	srv := &httpx.Server{
		Cfg: cfg, DB: database, Sessions: sessions, Engine: pool, Jobs: queue,
		Billing: &billing.Service{DB: database, Provider: "stub"},
		AI:      orch, Files: &files.Store{Root: cfg.DataDir}, Joint: &joint.Service{DB: database},
		Mail: &httpx.Mailbox{},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	for i := 0; i < cfg.JobWorkers; i++ {
		worker := fmt.Sprintf("worker-%d", i+1)
		go queue.Run(ctx, worker, srv.Handlers())
	}
	httpServer := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("listening", "addr", cfg.Addr, "engine", engine.EngineVersion())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http", "err", err)
			stop()
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	slog.Info("stopped")
}

func ensureAdmin(ctx context.Context, database *db.DB, cfg config.Config) error {
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		return nil
	}
	var n int
	if err := database.Read().QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE email = ?`, cfg.AdminEmail).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.AdminPassword), cfg.BcryptCost)
	if err != nil {
		return err
	}
	return database.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO users(id, email, password_hash, role, locale, email_verified, light_remaining, created_at)
VALUES(?, ?, ?, 'admin', 'zh-Hant', 1, 3, ?)`, uuid.NewString(), cfg.AdminEmail, string(hash), db.Now())
		return err
	})
}
