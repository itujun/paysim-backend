package config

import "testing"

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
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
