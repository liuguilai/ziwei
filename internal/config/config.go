package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is loaded from the environment. Secrets stay out of the repository.
type Config struct {
	Env                  string
	Addr                 string
	DataDir              string
	PublicBaseURL        string
	SessionKey           string
	BirthHMACKey         string
	CookieSecure         bool
	RequireEmailVerify   bool
	BcryptCost           int
	JobWorkers           int
	JobLease             time.Duration
	EnginePool           int
	EngineTimeout        time.Duration
	AIStubDelay          time.Duration
	PaymentProvider      string
	PaymentWebhookSecret string
	AdminEmail           string
	AdminPassword        string
	ReferralRewards      bool
	VectorMode           string
	BackupRecipient      string
}

func Load() (Config, error) {
	c := Config{
		Env:                  getenv("XINGXU_ENV", "development"),
		Addr:                 getenv("XINGXU_ADDR", ":8080"),
		DataDir:              getenv("XINGXU_DATA_DIR", "data"),
		PublicBaseURL:        strings.TrimRight(getenv("XINGXU_PUBLIC_BASE_URL", "http://127.0.0.1:8080"), "/"),
		SessionKey:           os.Getenv("XINGXU_SESSION_KEY"),
		BirthHMACKey:         os.Getenv("XINGXU_BIRTH_HMAC_KEY"),
		RequireEmailVerify:   getenv("XINGXU_REQUIRE_EMAIL_VERIFY", "false") == "true",
		BcryptCost:           getenvInt("XINGXU_BCRYPT_COST", 12),
		JobWorkers:           getenvInt("XINGXU_JOB_WORKERS", 2),
		JobLease:             time.Duration(getenvInt("XINGXU_JOB_LEASE_SECONDS", 30)) * time.Second,
		EnginePool:           getenvInt("XINGXU_ENGINE_POOL", 2),
		EngineTimeout:        time.Duration(getenvInt("XINGXU_ENGINE_TIMEOUT_MS", 8000)) * time.Millisecond,
		AIStubDelay:          time.Duration(getenvInt("XINGXU_AI_STUB_DELAY_MS", 1200)) * time.Millisecond,
		PaymentProvider:      getenv("XINGXU_PAYMENT_PROVIDER", "stub"),
		PaymentWebhookSecret: os.Getenv("XINGXU_PAYMENT_WEBHOOK_SECRET"),
		AdminEmail:           os.Getenv("XINGXU_ADMIN_EMAIL"),
		AdminPassword:        os.Getenv("XINGXU_ADMIN_PASSWORD"),
		ReferralRewards:      getenv("XINGXU_REFERRAL_REWARDS", "false") == "true",
		VectorMode:           getenv("XINGXU_VECTOR_MODE", "auto"),
		BackupRecipient:      os.Getenv("XINGXU_BACKUP_RECIPIENT"),
	}
	if c.Env == "development" {
		if c.SessionKey == "" {
			c.SessionKey = "dev-session-key-change-me-32b!"
		}
		if c.BirthHMACKey == "" {
			c.BirthHMACKey = "dev-birth-hmac-key-change-me"
		}
		if c.PaymentWebhookSecret == "" {
			c.PaymentWebhookSecret = "dev-payment-webhook-secret"
		}
	}
	if len(c.SessionKey) < 16 {
		return c, fmt.Errorf("XINGXU_SESSION_KEY must be at least 16 characters")
	}
	if len(c.BirthHMACKey) < 16 {
		return c, fmt.Errorf("XINGXU_BIRTH_HMAC_KEY must be at least 16 characters")
	}
	if c.PaymentWebhookSecret == "" {
		return c, fmt.Errorf("XINGXU_PAYMENT_WEBHOOK_SECRET is required outside development")
	}
	if c.BcryptCost < 4 || c.BcryptCost > 16 {
		return c, fmt.Errorf("XINGXU_BCRYPT_COST out of range")
	}
	if c.EnginePool < 1 {
		c.EnginePool = 1
	}
	if c.JobWorkers < 1 {
		c.JobWorkers = 1
	}
	c.CookieSecure = getenv("XINGXU_COOKIE_SECURE", boolStr(c.Env != "development")) == "true"
	return c, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getenvInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
