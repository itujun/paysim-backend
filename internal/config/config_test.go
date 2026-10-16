package config

import (
	"fmt"
	"os"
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
}

func TestLoad_Defaults(t *testing.T) {
	setRequired(t)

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
	if cfg.Features.SimulatedTopup || len(cfg.Warnings()) != 0 {
		t.Errorf("top-up simulasi harus mati secara default: %+v warnings=%v", cfg.Features, cfg.Warnings())
	}
	if i := cfg.Idempotency; i.ProcessingTTL != 60*time.Second || i.CompletedTTL != 24*time.Hour {
		t.Errorf("default idempotency tidak sesuai: %+v", i)
	}
	if m := cfg.Midtrans; m.Env != MidtransSandbox || m.IsProduction() || m.Timeout != 8*time.Second || m.NotificationURL != "" {
		t.Errorf("default midtrans tidak sesuai: %+v", m)
	}
}

func TestLoad_MidtransValid(t *testing.T) {
	setRequired(t)
	t.Setenv("MIDTRANS_ENV", "production")
	t.Setenv("MIDTRANS_SERVER_KEY", "Mid-server-prod")
	t.Setenv("MIDTRANS_CLIENT_KEY", "Mid-client-prod")
	t.Setenv("MIDTRANS_NOTIFICATION_URL", "https://abc.trycloudflare.com/api/webhooks/midtrans")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Midtrans.IsProduction() || cfg.Midtrans.ClientKey != "Mid-client-prod" {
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
		{"midtrans timeout >= request timeout", map[string]string{"MIDTRANS_TIMEOUT": "10s"}},
		{"midtrans timeout nol", map[string]string{"MIDTRANS_TIMEOUT": "0s"}},
		{"idempotency processing ttl <= request timeout", map[string]string{"IDEMPOTENCY_PROCESSING_TTL": "10s"}},
		{"idempotency completed ttl <= processing ttl", map[string]string{"IDEMPOTENCY_COMPLETED_TTL": "60s"}},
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
