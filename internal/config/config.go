// Package config memuat & memvalidasi seluruh environment variable saat startup.
// Ini satu-satunya package yang boleh membaca environment (fail fast).
package config

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
	EnvTest        = "test"
)

type Config struct {
	App      AppConfig
	HTTP     HTTPConfig
	Postgres PostgresConfig
	Redis    RedisConfig
}

type AppConfig struct {
	Env      string `env:"APP_ENV" envDefault:"development"`
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`
}

type HTTPConfig struct {
	Port            int           `env:"HTTP_PORT" envDefault:"8080"`
	ReadTimeout     time.Duration `env:"HTTP_READ_TIMEOUT" envDefault:"10s"`
	WriteTimeout    time.Duration `env:"HTTP_WRITE_TIMEOUT" envDefault:"15s"`
	IdleTimeout     time.Duration `env:"HTTP_IDLE_TIMEOUT" envDefault:"60s"`
	ShutdownTimeout time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" envDefault:"20s"`
}

type PostgresConfig struct {
	URL      string `env:"DATABASE_URL,required,notEmpty"`
	MaxConns int32  `env:"DATABASE_MAX_CONNS" envDefault:"10"`
	MinConns int32  `env:"DATABASE_MIN_CONNS" envDefault:"2"`
}

type RedisConfig struct {
	URL string `env:"REDIS_URL,required,notEmpty"`
}

func (c AppConfig) IsProduction() bool { return c.Env == EnvProduction }

// Load membaca file .env (jika ada, khusus dev lokal) lalu environment variable.
// Env var yang sudah di-set di proses selalu menang atas isi .env.
func Load() (*Config, error) {
	_ = godotenv.Load() // .env opsional; di container/production env di-inject langsung

	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		return nil, fmt.Errorf("config: parse env: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	var errs []error
	if !slices.Contains([]string{EnvDevelopment, EnvProduction, EnvTest}, c.App.Env) {
		errs = append(errs, fmt.Errorf("APP_ENV %q tidak valid", c.App.Env))
	}
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, c.App.LogLevel) {
		errs = append(errs, fmt.Errorf("LOG_LEVEL %q tidak valid", c.App.LogLevel))
	}
	if c.HTTP.Port < 1 || c.HTTP.Port > 65535 {
		errs = append(errs, fmt.Errorf("HTTP_PORT %d di luar rentang 1-65535", c.HTTP.Port))
	}
	if c.Postgres.MinConns < 0 || c.Postgres.MaxConns < 1 || c.Postgres.MinConns > c.Postgres.MaxConns {
		errs = append(errs, errors.New("DATABASE_MIN_CONNS/DATABASE_MAX_CONNS tidak valid"))
	}
	return errors.Join(errs...)
}
