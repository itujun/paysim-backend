package config

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
)

// isolateEnv menghapus SEMUA env var yang dibaca Config (daftar diambil dari tag struct, jadi
// field baru otomatis ikut) selama test. Tanpa ini nilai dari shell/`make` (Makefile meng-export
// .env) bocor ke test default — mis. ENABLE_SIMULATED_TOPUP=true di .env lokal.
func isolateEnv(t *testing.T) {
	t.Helper()
	params, err := env.GetFieldParams(&Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range params {
		t.Setenv(p.Key, "") // mendaftarkan pemulihan nilai asli setelah test
		if err := os.Unsetenv(p.Key); err != nil {
			t.Fatal(err)
		}
	}
}

func setRequired(t *testing.T) {
	t.Helper()
	isolateEnv(t)
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MIDTRANS_SERVER_KEY", "SB-Mid-server-test")
	t.Setenv("WEBHOOK_SECRET_KEY", "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=") // byte 0..31
	// Opsional, tetapi kosong memicu WARN (TestWarnings_MidtransNotificationURLEmpty) — diisi
	// agar test lain hanya melihat warning yang sedang diujinya.
	t.Setenv("MIDTRANS_NOTIFICATION_URL", "https://paysim.test/api/webhooks/midtrans")
}

func TestLoad_Defaults(t *testing.T) {
	setRequired(t)
	t.Setenv("MIDTRANS_NOTIFICATION_URL", "") // nilai default sungguhan

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.HTTP.Port != 8080 || cfg.App.Env != EnvDevelopment {
		t.Errorf("default tidak sesuai: port=%d env=%s", cfg.HTTP.Port, cfg.App.Env)
	}
	if cfg.Auth.AccessTTL != 15*time.Minute || cfg.Auth.RefreshTTL != 168*time.Hour || cfg.Auth.JWTIssuer != "paysim" {
		t.Errorf("default auth tidak sesuai: %+v", cfg.Auth)
	}
	if cfg.HTTP.RequestTimeout != 10*time.Second {
		t.Errorf("default request timeout = %v", cfg.HTTP.RequestTimeout)
	}
	// Satu-satunya WARN default: notification URL Midtrans belum diisi.
	if w := cfg.Warnings(); cfg.Features.SimulatedTopup || cfg.Features.APIDocs || len(w) != 1 || !strings.Contains(w[0], "MIDTRANS_NOTIFICATION_URL") {
		t.Errorf("fitur opsional (top-up simulasi, API docs) harus mati secara default: %+v warnings=%v", cfg.Features, w)
	}
	if i := cfg.Idempotency; i.ProcessingTTL != 60*time.Second || i.CompletedTTL != 24*time.Hour {
		t.Errorf("default idempotency tidak sesuai: %+v", i)
	}
	rl := cfg.RateLimit
	if !rl.Enabled || rl.RedisTimeout != 250*time.Millisecond || len(cfg.HTTP.TrustedProxies) != 0 ||
		rl.Register != (Rate{10, time.Hour}) || rl.Login != (Rate{10, time.Minute}) ||
		rl.LoginEmail != (Rate{10, 15 * time.Minute}) || rl.Refresh != (Rate{30, time.Minute}) || rl.Logout != (Rate{30, time.Minute}) ||
		rl.Transfer != (Rate{20, time.Minute}) || rl.Topup != (Rate{5, time.Minute}) ||
		rl.SimulatedTopup != (Rate{10, time.Minute}) || rl.PaymentCreate != (Rate{60, time.Minute}) || rl.Checkout != (Rate{20, time.Minute}) || rl.WebhookSecret != (Rate{5, time.Hour}) || rl.APIKey != (Rate{5, time.Hour}) || rl.MerchantSettings != (Rate{30, time.Hour}) || rl.Refund != (Rate{30, time.Minute}) || rl.AdminWrite != (Rate{60, time.Minute}) {
		t.Errorf("default rate limit tidak sesuai: %+v proxies=%v", rl, cfg.HTTP.TrustedProxies)
	}
	if w := cfg.Webhook; w.Timeout != 10*time.Second || w.MaxAttempts != 5 || w.RetryBase != 30*time.Second ||
		w.Workers != 5 || w.PollInterval != 5*time.Second || w.AllowPrivateTargets || w.Lease() <= w.RunTimeout() || w.RunTimeout() <= w.Timeout {
		t.Errorf("default webhook tidak sesuai: %+v", w)
	}
	if w := cfg.Worker; w.PaymentExpiryInterval != time.Minute || w.PaymentExpiryBatch != 500 {
		t.Errorf("default worker tidak sesuai: %+v", w)
	}
	if cfg.App.PublicURL != "" {
		t.Errorf("PUBLIC_APP_URL default = %q; want kosong", cfg.App.PublicURL)
	}
	if m := cfg.Midtrans; m.Env != MidtransSandbox || m.IsProduction() || m.Timeout != 8*time.Second || m.NotificationURL != "" || m.FinishURL != "" {
		t.Errorf("default midtrans tidak sesuai: %+v", m)
	}
	if cfg.Metrics.Addr != "127.0.0.1:9091" {
		t.Errorf("METRICS_ADDR default = %q; want loopback 127.0.0.1:9091", cfg.Metrics.Addr)
	}
}

func TestLoad_MidtransValid(t *testing.T) {
	setRequired(t)
	t.Setenv("MIDTRANS_ENV", "production")
	t.Setenv("MIDTRANS_SERVER_KEY", "Mid-server-prod")
	t.Setenv("MIDTRANS_CLIENT_KEY", "Mid-client-prod")
	t.Setenv("MIDTRANS_NOTIFICATION_URL", "https://abc.trycloudflare.com/api/webhooks/midtrans")
	t.Setenv("MIDTRANS_FINISH_URL", "http://localhost:5173/user/topups/finish")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Midtrans.IsProduction() || cfg.Midtrans.ClientKey != "Mid-client-prod" ||
		cfg.Midtrans.FinishURL != "http://localhost:5173/user/topups/finish" {
		t.Errorf("midtrans tidak sesuai: %+v", cfg.Midtrans)
	}
}

func TestLoad_FailFast(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{"database url kosong", map[string]string{"DATABASE_URL": ""}},
		{"redis url kosong", map[string]string{"REDIS_URL": ""}},
		{"app env tidak valid", map[string]string{"APP_ENV": "staging"}},
		{"log level tidak valid", map[string]string{"LOG_LEVEL": "verbose"}},
		{"port di luar rentang", map[string]string{"HTTP_PORT": "70000"}},
		{"min conns > max conns", map[string]string{"DATABASE_MIN_CONNS": "20", "DATABASE_MAX_CONNS": "5"}},
		{"jwt secret kosong", map[string]string{"JWT_SECRET": ""}},
		{"jwt secret < 32 byte", map[string]string{"JWT_SECRET": "terlalu-pendek"}},
		{"refresh ttl <= access ttl", map[string]string{"JWT_ACCESS_TTL": "1h", "JWT_REFRESH_TTL": "30m"}},
		{"request timeout >= write timeout", map[string]string{"HTTP_REQUEST_TIMEOUT": "15s", "HTTP_WRITE_TIMEOUT": "15s"}},
		{"midtrans server key kosong", map[string]string{"MIDTRANS_SERVER_KEY": ""}},
		{"midtrans env tidak valid", map[string]string{"MIDTRANS_ENV": "staging"}},
		{"midtrans production + server key sandbox", map[string]string{"MIDTRANS_ENV": "production"}},
		{"midtrans production + client key sandbox", map[string]string{
			"MIDTRANS_ENV": "production", "MIDTRANS_SERVER_KEY": "Mid-server-prod", "MIDTRANS_CLIENT_KEY": "SB-Mid-client-x",
		}},
		{"midtrans notification url http", map[string]string{"MIDTRANS_NOTIFICATION_URL": "http://localhost:8080/api/webhooks/midtrans"}},
		{"midtrans notification url relatif", map[string]string{"MIDTRANS_NOTIFICATION_URL": "/api/webhooks/midtrans"}},
		{"midtrans finish url relatif", map[string]string{"MIDTRANS_FINISH_URL": "/user/topups/finish"}},
		{"midtrans finish url skema lain", map[string]string{"MIDTRANS_FINISH_URL": "javascript:alert(1)"}},
		{"webhook secret key bukan base64", map[string]string{"WEBHOOK_SECRET_KEY": "bukan-base64!"}},
		{"webhook secret key 16 byte", map[string]string{"WEBHOOK_SECRET_KEY": "AAECAwQFBgcICQoLDA0ODw=="}},
		{"webhook timeout nol", map[string]string{"WEBHOOK_TIMEOUT": "0s"}},
		{"metrics addr tanpa port", map[string]string{"METRICS_ADDR": "127.0.0.1"}},
		{"metrics addr port bukan angka", map[string]string{"METRICS_ADDR": ":metrics"}},
		{"metrics addr port 0", map[string]string{"METRICS_ADDR": ":0"}},
		{"metrics addr = HTTP_PORT", map[string]string{"METRICS_ADDR": ":8080"}},
		{"webhook timeout > 30s", map[string]string{"WEBHOOK_TIMEOUT": "31s"}},
		{"webhook max attempts nol", map[string]string{"WEBHOOK_MAX_ATTEMPTS": "0"}},
		{"webhook workers nol", map[string]string{"WEBHOOK_WORKERS": "0"}},
		{"webhook retry base < 1s", map[string]string{"WEBHOOK_RETRY_BASE": "500ms"}},
		{"webhook poll < 1s", map[string]string{"WEBHOOK_POLL_INTERVAL": "100ms"}},
		{"webhook secret key kosong", map[string]string{"WEBHOOK_SECRET_KEY": ""}},
		{"public url relatif", map[string]string{"PUBLIC_APP_URL": "/pay"}},
		{"public url skema lain", map[string]string{"PUBLIC_APP_URL": "javascript:alert(1)"}},
		{"public url dengan query", map[string]string{"PUBLIC_APP_URL": "https://paysim.test/?x=1"}},
		{"public url dengan kredensial", map[string]string{"PUBLIC_APP_URL": "https://u:p@paysim.test"}},
		{"payment expiry interval < 1s", map[string]string{"PAYMENT_EXPIRY_INTERVAL": "500ms"}},
		{"payment expiry batch nol", map[string]string{"PAYMENT_EXPIRY_BATCH": "0"}},
		{"payment expiry batch > 10000", map[string]string{"PAYMENT_EXPIRY_BATCH": "10001"}},
		{"rate payment create nol", map[string]string{"RATE_LIMIT_PAYMENT_CREATE": "0/1m"}},
		{"midtrans timeout >= request timeout", map[string]string{"MIDTRANS_TIMEOUT": "10s"}},
		{"midtrans timeout nol", map[string]string{"MIDTRANS_TIMEOUT": "0s"}},
		{"idempotency processing ttl <= request timeout", map[string]string{"IDEMPOTENCY_PROCESSING_TTL": "10s"}},
		{"idempotency completed ttl <= processing ttl", map[string]string{"IDEMPOTENCY_COMPLETED_TTL": "60s"}},
		{"rate tanpa periode", map[string]string{"RATE_LIMIT_LOGIN": "10"}},
		{"rate nol", map[string]string{"RATE_LIMIT_LOGIN": "0/1m"}},
		{"rate negatif", map[string]string{"RATE_LIMIT_TRANSFER": "-1/1m"}},
		{"rate durasi salah", map[string]string{"RATE_LIMIT_REGISTER": "10/jam"}},
		{"rate interval < 1ns", map[string]string{"RATE_LIMIT_REFRESH": "10/5ns"}},
		{"rate limit enabled bukan bool", map[string]string{"RATE_LIMIT_ENABLED": "kadang"}},
		{"redis timeout nol", map[string]string{"RATE_LIMIT_REDIS_TIMEOUT": "0s"}},
		{"redis timeout >= request timeout", map[string]string{"RATE_LIMIT_REDIS_TIMEOUT": "10s"}},
		{"trusted proxies tidak valid", map[string]string{"TRUSTED_PROXIES": "10.0.0.0/8,caddy"}},
		{"production tanpa trusted proxies", map[string]string{"APP_ENV": "production"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequired(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatal("Load() seharusnya gagal")
			}
		})
	}
}

func TestSecureCookies(t *testing.T) {
	for env, want := range map[string]bool{EnvDevelopment: false, EnvTest: true, EnvProduction: true} {
		if got := (AppConfig{Env: env}).SecureCookies(); got != want {
			t.Errorf("SecureCookies(%s) = %v; want %v", env, got, want)
		}
	}
}

func TestWarnings_SimulatedTopupInProduction(t *testing.T) {
	for _, tc := range []struct {
		env     string
		enabled bool
		warn    bool
	}{
		{EnvProduction, true, true},
		{EnvProduction, false, false},
		{EnvDevelopment, true, false},
		{EnvTest, true, false},
	} {
		setRequired(t)
		t.Setenv("APP_ENV", tc.env)
		t.Setenv("TRUSTED_PROXIES", "172.18.0.0/16")
		t.Setenv("ENABLE_SIMULATED_TOPUP", fmt.Sprint(tc.enabled))
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Features.SimulatedTopup != tc.enabled || (len(cfg.Warnings()) > 0) != tc.warn {
			t.Errorf("%s enabled=%v: features=%+v warnings=%v; want warn=%v", tc.env, tc.enabled, cfg.Features, cfg.Warnings(), tc.warn)
		}
	}
}

func TestLoad_SimulatedTopupInvalidBool(t *testing.T) {
	setRequired(t)
	t.Setenv("ENABLE_SIMULATED_TOPUP", "kadang")
	if _, err := Load(); err == nil {
		t.Fatal("ENABLE_SIMULATED_TOPUP bukan bool seharusnya gagal")
	}
}

func TestLoad_RateLimitAndProxies(t *testing.T) {
	setRequired(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("TRUSTED_PROXIES", "172.18.0.0/16, 10.0.0.5,fd00::/8")
	t.Setenv("RATE_LIMIT_LOGIN", "3/30s")
	t.Setenv("RATE_LIMIT_ENABLED", "false")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.HTTP.TrustedProxies; len(got) != 3 || got[1] != "10.0.0.5" {
		t.Errorf("TrustedProxies = %q", got)
	}
	if cfg.RateLimit.Login != (Rate{3, 30 * time.Second}) {
		t.Errorf("Login = %+v", cfg.RateLimit.Login)
	}
	if w := cfg.Warnings(); len(w) != 1 || !strings.Contains(w[0], "RATE_LIMIT_ENABLED") {
		t.Errorf("Warnings = %v; want satu WARN rate limit mati di production", w)
	}
}

func TestLoad_PublicURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://paysim.test/":       "https://paysim.test",
		"http://localhost:5173":      "http://localhost:5173",
		"https://paysim.test/app///": "https://paysim.test/app",
	} {
		setRequired(t)
		t.Setenv("PUBLIC_APP_URL", in)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if cfg.App.PublicURL != want {
			t.Errorf("PUBLIC_APP_URL %q → %q; want %q (tanpa garis miring akhir)", in, cfg.App.PublicURL, want)
		}
	}
}

func TestLoad_WebhookSecretKey(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	b := cfg.Webhook.SecretKeyBytes()
	if len(b) != 32 || b[0] != 0 || b[31] != 31 {
		t.Errorf("SecretKeyBytes = %v", b)
	}
}

func TestWarnings_WebhookPrivateTargetsInProduction(t *testing.T) {
	setRequired(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("TRUSTED_PROXIES", "172.18.0.0/16")
	t.Setenv("WEBHOOK_ALLOW_PRIVATE_TARGETS", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if w := cfg.Warnings(); len(w) != 1 || !strings.Contains(w[0], "WEBHOOK_ALLOW_PRIVATE_TARGETS") {
		t.Errorf("Warnings = %v", w)
	}
}

func TestWarnings_MidtransNotificationURLEmpty(t *testing.T) {
	for _, appEnv := range []string{EnvDevelopment, EnvProduction} {
		setRequired(t)
		t.Setenv("APP_ENV", appEnv)
		t.Setenv("TRUSTED_PROXIES", "172.18.0.0/16")
		t.Setenv("MIDTRANS_NOTIFICATION_URL", "")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if w := cfg.Warnings(); len(w) != 1 || !strings.Contains(w[0], "MIDTRANS_NOTIFICATION_URL") || !strings.Contains(w[0], "/api/webhooks/midtrans") {
			t.Errorf("%s: Warnings = %v; want satu WARN notification URL kosong", appEnv, w)
		}
	}
}

func TestLoad_MetricsAddr(t *testing.T) {
	for _, addr := range []string{":9091", "0.0.0.0:9100", "[::1]:9091"} {
		setRequired(t)
		t.Setenv("METRICS_ADDR", addr)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("METRICS_ADDR %q: %v", addr, err)
		}
		if cfg.Metrics.Addr != addr {
			t.Errorf("METRICS_ADDR %q → %q", addr, cfg.Metrics.Addr)
		}
	}
}

// paysim-migrate hanya butuh DATABASE_URL: secret API yang tidak di-inject ke job migrasi tidak
// boleh membuatnya gagal start.
func TestLoadPostgres_OnlyDatabase(t *testing.T) {
	isolateEnv(t)
	t.Setenv("DATABASE_URL", "postgres://u:p@db:5432/x")
	pg, err := LoadPostgres()
	if err != nil {
		t.Fatalf("LoadPostgres tanpa JWT/Midtrans/Redis: %v", err)
	}
	if pg.URL != "postgres://u:p@db:5432/x" || pg.MaxConns != 10 {
		t.Errorf("pg = %+v", pg)
	}

	isolateEnv(t)
	if _, err := LoadPostgres(); err == nil {
		t.Error("DATABASE_URL kosong harus error")
	}
}
