package config

import (
	"testing"
	"time"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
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
