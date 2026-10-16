// Package config memuat & memvalidasi seluruh environment variable saat startup.
// Ini satu-satunya package yang boleh membaca environment (fail fast).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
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
	App         AppConfig
	HTTP        HTTPConfig
	Postgres    PostgresConfig
	Redis       RedisConfig
	Auth        AuthConfig
	Midtrans    MidtransConfig
	Features    FeatureConfig
	Idempotency IdempotencyConfig
}

// IdempotencyConfig: masa hidup state Idempotency-Key di Redis (database-design Bagian 6).
type IdempotencyConfig struct {
	// ProcessingTTL: batas status processing bila request mati di tengah jalan (crash/panic
	// yang tidak sempat melepas key). Wajib > HTTP_REQUEST_TIMEOUT — request yang masih berjalan
	// tidak boleh kehilangan key-nya ke retry.
	ProcessingTTL time.Duration `env:"IDEMPOTENCY_PROCESSING_TTL" envDefault:"60s"`
	// CompletedTTL: berapa lama response deterministik diputar ulang untuk retry.
	CompletedTTL time.Duration `env:"IDEMPOTENCY_COMPLETED_TTL" envDefault:"24h"`
}

// FeatureConfig: fitur opsional yang default-nya mati di semua env.
type FeatureConfig struct {
	// SimulatedTopup mengaktifkan POST /api/wallet/topup/simulated (top-up tanpa pembayaran,
	// jalur cadangan demo US2.2). Mati → route tidak didaftarkan sama sekali (404).
	SimulatedTopup bool `env:"ENABLE_SIMULATED_TOPUP" envDefault:"false"`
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
	// RequestTimeout = deadline ctx tiap request (query DB, antrean hashing). Wajib < WriteTimeout
	// agar handler masih sempat menulis 503 sebelum koneksi diputus server.
	RequestTimeout time.Duration `env:"HTTP_REQUEST_TIMEOUT" envDefault:"10s"`
}

type PostgresConfig struct {
	URL      string `env:"DATABASE_URL,required,notEmpty"`
	MaxConns int32  `env:"DATABASE_MAX_CONNS" envDefault:"10"`
	MinConns int32  `env:"DATABASE_MIN_CONNS" envDefault:"2"`
}

type RedisConfig struct {
	URL string `env:"REDIS_URL,required,notEmpty"`
}

type AuthConfig struct {
	JWTSecret  string        `env:"JWT_SECRET,required,notEmpty"`
	JWTIssuer  string        `env:"JWT_ISSUER" envDefault:"paysim"`
	AccessTTL  time.Duration `env:"JWT_ACCESS_TTL" envDefault:"15m"`
	RefreshTTL time.Duration `env:"JWT_REFRESH_TTL" envDefault:"168h"`
}

const (
	MidtransSandbox    = "sandbox"
	MidtransProduction = "production"
)

// MidtransConfig: environment Midtrans independen dari APP_ENV — deploy production PaySim
// tetap memakai Midtrans Sandbox (tidak ada uang asli).
type MidtransConfig struct {
	// ServerKey rahasia: Basic Auth ke Snap/Core API & bahan signature webhook.
	ServerKey string `env:"MIDTRANS_SERVER_KEY,required,notEmpty"`
	// ClientKey publik; hanya dibutuhkan frontend bila memakai popup snap.js (alur redirect tidak).
	ClientKey string `env:"MIDTRANS_CLIENT_KEY"`
	Env       string `env:"MIDTRANS_ENV" envDefault:"sandbox"`
	// NotificationURL opsional: dikirim sebagai header X-Override-Notification per transaksi
	// (dev via tunnel). Kosong → Midtrans memakai Notification URL di dashboard.
	NotificationURL string `env:"MIDTRANS_NOTIFICATION_URL"`
	// Timeout panggilan HTTP ke Midtrans. Wajib < HTTP_REQUEST_TIMEOUT agar error Midtrans
	// masih sempat dipetakan ke response sebelum deadline request habis.
	Timeout time.Duration `env:"MIDTRANS_TIMEOUT" envDefault:"8s"`
}

// midtransSandboxKeyPrefix: key sandbox berawalan "SB-"; dipakai di production = salah konfigurasi.
const midtransSandboxKeyPrefix = "SB-"

func (c MidtransConfig) IsProduction() bool { return c.Env == MidtransProduction }

// minJWTSecretLen: HS256 memakai kunci 256-bit; secret lebih pendek melemahkan signature.
const minJWTSecretLen = 32

func (c AppConfig) IsProduction() bool { return c.Env == EnvProduction }

// Warnings: kombinasi konfigurasi yang sah tetapi berisiko — dicatat WARN saat startup, tidak
// menggagalkan start (demo portofolio di production memang boleh menyalakan top-up simulasi).
func (c *Config) Warnings() []string {
	var w []string
	if c.Features.SimulatedTopup && c.App.IsProduction() {
		w = append(w, "ENABLE_SIMULATED_TOPUP=true di APP_ENV=production: endpoint top-up tanpa pembayaran aktif")
	}
	return w
}

// SecureCookies: cookie diberi flag Secure (hanya dikirim lewat HTTPS) di semua env
// kecuali development, karena dev lokal berjalan di http://localhost tanpa TLS.
func (c AppConfig) SecureCookies() bool { return c.Env != EnvDevelopment }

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
	if c.HTTP.RequestTimeout <= 0 || c.HTTP.RequestTimeout >= c.HTTP.WriteTimeout {
		errs = append(errs, errors.New("HTTP_REQUEST_TIMEOUT harus > 0 dan < HTTP_WRITE_TIMEOUT"))
	}
	if len(c.Auth.JWTSecret) < minJWTSecretLen {
		errs = append(errs, fmt.Errorf("JWT_SECRET minimal %d byte (buat dengan: openssl rand -base64 48)", minJWTSecretLen))
	}
	if c.Auth.AccessTTL <= 0 || c.Auth.RefreshTTL <= c.Auth.AccessTTL {
		errs = append(errs, errors.New("JWT_ACCESS_TTL harus > 0 dan JWT_REFRESH_TTL harus > JWT_ACCESS_TTL"))
	}
	if c.Idempotency.ProcessingTTL <= c.HTTP.RequestTimeout || c.Idempotency.CompletedTTL <= c.Idempotency.ProcessingTTL {
		errs = append(errs, errors.New("IDEMPOTENCY_PROCESSING_TTL harus > HTTP_REQUEST_TIMEOUT dan IDEMPOTENCY_COMPLETED_TTL harus > IDEMPOTENCY_PROCESSING_TTL"))
	}
	errs = append(errs, c.Midtrans.validate(c.HTTP.RequestTimeout)...)
	return errors.Join(errs...)
}

func (c MidtransConfig) validate(requestTimeout time.Duration) []error {
	var errs []error
	if !slices.Contains([]string{MidtransSandbox, MidtransProduction}, c.Env) {
		errs = append(errs, fmt.Errorf("MIDTRANS_ENV %q tidak valid (sandbox | production)", c.Env))
	}
	// Akun sandbox lama bisa punya key tanpa prefix, jadi hanya kombinasi yang pasti salah ditolak.
	if c.IsProduction() && (strings.HasPrefix(c.ServerKey, midtransSandboxKeyPrefix) ||
		strings.HasPrefix(c.ClientKey, midtransSandboxKeyPrefix)) {
		errs = append(errs, errors.New("MIDTRANS_ENV=production tetapi key berawalan SB- (key sandbox)"))
	}
	if c.NotificationURL != "" {
		if u, err := url.Parse(c.NotificationURL); err != nil || u.Scheme != "https" || u.Host == "" {
			errs = append(errs, errors.New("MIDTRANS_NOTIFICATION_URL harus URL absolut https:// (Midtrans tidak bisa menjangkau localhost)"))
		}
	}
	if c.Timeout <= 0 || c.Timeout >= requestTimeout {
		errs = append(errs, errors.New("MIDTRANS_TIMEOUT harus > 0 dan < HTTP_REQUEST_TIMEOUT"))
	}
	return errs
}
