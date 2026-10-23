// Package config memuat & memvalidasi seluruh environment variable saat startup.
// Ini satu-satunya package yang boleh membaca environment (fail fast).
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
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
	RateLimit   RateLimitConfig
	Worker      WorkerConfig
	Webhook     WebhookConfig
	Metrics     MetricsConfig
}

// MetricsConfig: endpoint /metrics Prometheus (T4.4) di listener TERPISAH dari API publik.
type MetricsConfig struct {
	// Addr host:port listener metrik. Default loopback (aman bila proses jalan langsung di VPS).
	// Di container: ":9091" TANPA `ports:` — hanya Prometheus di network compose yang menjangkau,
	// dan reverse proxy tidak pernah meneruskannya. Selalu aktif (kosong = default).
	Addr string `env:"METRICS_ADDR" envDefault:"127.0.0.1:9091"`
}

// WebhookConfig: webhook keluar PaySim → merchant.
type WebhookConfig struct {
	// SecretKey: kunci AES-256 (base64 standar, tepat 32 byte) untuk mengenkripsi secret HMAC
	// webhook merchant di DB. Wajib — tanpa kunci, merchant tidak bisa didaftarkan. Mengganti kunci
	// membuat secret tersimpan tidak terbaca (merchant wajib rotate).
	SecretKey string `env:"WEBHOOK_SECRET_KEY,required,notEmpty"`

	// Pengiriman (T2.7–T2.8): per percobaan, jumlah percobaan maksimum (PRD US3.3: 5), jeda
	// retry pertama (berlipat dua per percobaan: 30s, 1m, 2m, 4m), pengiriman serentak, polling.
	Timeout      time.Duration `env:"WEBHOOK_TIMEOUT" envDefault:"10s"`
	MaxAttempts  int           `env:"WEBHOOK_MAX_ATTEMPTS" envDefault:"5"`
	RetryBase    time.Duration `env:"WEBHOOK_RETRY_BASE" envDefault:"30s"`
	Workers      int           `env:"WEBHOOK_WORKERS" envDefault:"5"`
	PollInterval time.Duration `env:"WEBHOOK_POLL_INTERVAL" envDefault:"5s"`
	// AllowPrivateTargets mematikan proteksi SSRF (target localhost/jaringan privat) — HANYA dev
	// lokal (merchant demo di localhost). Menyala di production → WARN saat startup.
	AllowPrivateTargets bool `env:"WEBHOOK_ALLOW_PRIVATE_TARGETS" envDefault:"false"`
}

// RunTimeout: batas satu putaran dispatcher. Batch = Workers×2 dengan Workers serentak → paling
// lama dua gelombang kirim berurutan.
func (c WebhookConfig) RunTimeout() time.Duration { return 2*c.Timeout + 10*time.Second }

// Lease: event yang diklaim tersembunyi dari worker lain lebih lama dari satu putaran penuh,
// sehingga tidak pernah dikirim ganda oleh proses yang masih hidup.
func (c WebhookConfig) Lease() time.Duration { return c.RunTimeout() + 30*time.Second }

// SecretKeyBytes: SecretKey yang sudah didekode (tervalidasi saat Load).
func (c WebhookConfig) SecretKeyBytes() []byte {
	b, _ := base64.StdEncoding.DecodeString(c.SecretKey)
	return b
}

// WorkerConfig: job latar belakang di proses API (internal/worker).
type WorkerConfig struct {
	// Scanner auto-expire invoice (T2.3). Checkout menolak invoice lewat batas walau scanner
	// belum jalan, jadi interval hanya menentukan seberapa cepat status di daftar ikut berubah.
	PaymentExpiryInterval time.Duration `env:"PAYMENT_EXPIRY_INTERVAL" envDefault:"1m"`
	PaymentExpiryBatch    int           `env:"PAYMENT_EXPIRY_BATCH" envDefault:"500"` // baris per UPDATE
}

// RateLimitConfig: batas per endpoint sensitif (T4.2). Format nilai "N/durasi", mis. "10/1m".
type RateLimitConfig struct {
	// Enabled=false mematikan semua limit (e2e/uji beban lokal). Di production dicatat WARN.
	Enabled bool `env:"RATE_LIMIT_ENABLED" envDefault:"true"`
	// RedisTimeout: batas tunggu Redis per request sebelum jatuh ke limiter lokal. Pendek, karena
	// berlaku untuk setiap login/transfer saat Redis menggantung.
	RedisTimeout time.Duration `env:"RATE_LIMIT_REDIS_TIMEOUT" envDefault:"250ms"`

	Register Rate `env:"RATE_LIMIT_REGISTER" envDefault:"10/1h"` // per IP, user & merchant berbagi
	Login    Rate `env:"RATE_LIMIT_LOGIN" envDefault:"10/1m"`    // per IP, semua percobaan
	// LoginEmail: per email, hanya percobaan GAGAL (401) — longgar agar tidak menjadi alat
	// mengunci akun orang lain.
	LoginEmail     Rate `env:"RATE_LIMIT_LOGIN_EMAIL" envDefault:"10/15m"`
	Refresh        Rate `env:"RATE_LIMIT_REFRESH" envDefault:"30/1m"`         // per IP
	Logout         Rate `env:"RATE_LIMIT_LOGOUT" envDefault:"30/1m"`          // per IP, longgar: hanya meredam banjir query
	Transfer       Rate `env:"RATE_LIMIT_TRANSFER" envDefault:"20/1m"`        // per user
	Topup          Rate `env:"RATE_LIMIT_TOPUP" envDefault:"5/1m"`            // per user; tiap request = transaksi Snap
	SimulatedTopup Rate `env:"RATE_LIMIT_TOPUP_SIMULATED" envDefault:"10/1m"` // per user
	// Per merchant, berbagi jatah antara Payment API (API key) & dashboard (JWT). Longgar: satu
	// invoice per pesanan pelanggan; hanya meredam integrasi yang loop.
	PaymentCreate    Rate `env:"RATE_LIMIT_PAYMENT_CREATE" envDefault:"60/1m"`
	Checkout         Rate `env:"RATE_LIMIT_CHECKOUT" envDefault:"20/1m"`          // per user, setara transfer
	WebhookSecret    Rate `env:"RATE_LIMIT_WEBHOOK_SECRET" envDefault:"5/1h"`     // per merchant, rotasi secret
	APIKey           Rate `env:"RATE_LIMIT_API_KEY" envDefault:"5/1h"`            // per merchant, rotasi API key
	MerchantSettings Rate `env:"RATE_LIMIT_MERCHANT_SETTINGS" envDefault:"30/1h"` // per merchant, ubah callback URL
	Refund           Rate `env:"RATE_LIMIT_REFUND" envDefault:"30/1m"`            // per merchant, dua pintu berbagi
	AdminWrite       Rate `env:"RATE_LIMIT_ADMIN_WRITE" envDefault:"60/1m"`       // per admin: aksi tulis panel
}

// Rate = Limit request per Period. Bentuk field sama dengan domain.RateLimit (bisa dikonversi
// langsung) tanpa config mengimpor domain.
type Rate struct {
	Limit  int
	Period time.Duration
}

// UnmarshalText membaca "N/durasi" (mis. "10/15m"); dipanggil caarlos0/env.
func (r *Rate) UnmarshalText(b []byte) error {
	n, d, ok := strings.Cut(string(b), "/")
	limit, errN := strconv.Atoi(n)
	period, errD := time.ParseDuration(d)
	if !ok || errN != nil || errD != nil || limit < 1 || period <= 0 || period/time.Duration(limit) <= 0 {
		return fmt.Errorf("rate %q tidak valid (format N/durasi, mis. 10/1m)", b)
	}
	*r = Rate{Limit: limit, Period: period}
	return nil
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
	// APIDocs menyajikan Swagger UI + spec OpenAPI di /api/docs/ (publik, tanpa data pengguna).
	// Mati → route tidak didaftarkan (404). Dokumentasi bukan rahasia (keamanan tidak bergantung
	// pada obscurity), tetapi permukaan non-esensial dinyalakan secara sadar per deployment.
	APIDocs bool `env:"ENABLE_API_DOCS" envDefault:"false"`
}

type AppConfig struct {
	Env      string `env:"APP_ENV" envDefault:"development"`
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`
	// PublicURL opsional: origin frontend (mis. https://paysim.example), dipakai menyusun tautan
	// yang dibagikan ke pengguna — checkout_url invoice = PublicURL + "/pay/{id}". Kosong =
	// checkout_url null (merchant menyusun tautan sendiri).
	PublicURL string `env:"PUBLIC_APP_URL"`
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
	// TrustedProxies: IP/CIDR reverse proxy (Caddy) yang header X-Forwarded-For-nya dipercaya
	// untuk menentukan IP klien. Kosong = tidak ada (IP koneksi langsung). Wajib diisi di
	// production: tanpa itu semua klien terlihat ber-IP Caddy dan berbagi satu jatah rate limit.
	TrustedProxies []string `env:"TRUSTED_PROXIES" envSeparator:","`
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
	// FinishURL opsional: halaman frontend tujuan setelah pembayaran di Snap (callbacks.finish).
	// http diizinkan — yang membuka URL ini browser user, bukan server Midtrans.
	FinishURL string `env:"MIDTRANS_FINISH_URL"`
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
	if !c.RateLimit.Enabled && c.App.IsProduction() {
		w = append(w, "RATE_LIMIT_ENABLED=false di APP_ENV=production: login/register/transfer tanpa rate limit")
	}
	if c.Webhook.AllowPrivateTargets && c.App.IsProduction() {
		w = append(w, "WEBHOOK_ALLOW_PRIVATE_TARGETS=true di APP_ENV=production: proteksi SSRF webhook mati")
	}
	// Semua env: tanpa override, tujuan notifikasi = setelan dashboard Midtrans yang tidak
	// ter-versi (mis. sisa proyek lain / tunnel yang sudah mati) → top-up sukses di Midtrans
	// tetapi tertahan pending di PaySim tanpa kredit, dan kesalahannya hanya terlihat di email Midtrans.
	if c.Midtrans.NotificationURL == "" {
		w = append(w, "MIDTRANS_NOTIFICATION_URL kosong: notifikasi top-up dikirim ke Notification URL di dashboard Midtrans "+
			"(wajib https://<host>/api/webhooks/midtrans) — bila salah atau tunnel mati, top-up tertahan pending tanpa kredit")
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
	// "a, b" di .env lazim ditulis dengan spasi setelah koma.
	for i, p := range cfg.HTTP.TrustedProxies {
		cfg.HTTP.TrustedProxies[i] = strings.TrimSpace(p)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	cfg.App.PublicURL = strings.TrimRight(cfg.App.PublicURL, "/")
	return &cfg, nil
}

// LoadPostgres membaca hanya konfigurasi PostgreSQL (DATABASE_URL, …) — untuk paysim-migrate,
// yang tidak boleh gagal start hanya karena secret API (JWT, Midtrans) tidak di-inject ke job migrasi.
func LoadPostgres() (PostgresConfig, error) {
	_ = godotenv.Load()
	var pg PostgresConfig
	if err := env.Parse(&pg); err != nil {
		return PostgresConfig{}, fmt.Errorf("config: parse env: %w", err)
	}
	return pg, nil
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
	if c.RateLimit.RedisTimeout <= 0 || c.RateLimit.RedisTimeout >= c.HTTP.RequestTimeout {
		errs = append(errs, errors.New("RATE_LIMIT_REDIS_TIMEOUT harus > 0 dan < HTTP_REQUEST_TIMEOUT"))
	}
	if b, err := base64.StdEncoding.DecodeString(c.Webhook.SecretKey); err != nil || len(b) != 32 {
		errs = append(errs, errors.New("WEBHOOK_SECRET_KEY harus base64 dari tepat 32 byte (buat dengan: openssl rand -base64 32)"))
	}
	if w := c.Webhook; w.Timeout <= 0 || w.Timeout > 30*time.Second || w.MaxAttempts < 1 || w.MaxAttempts > 20 ||
		w.RetryBase < time.Second || w.Workers < 1 || w.Workers > 50 || w.PollInterval < time.Second {
		errs = append(errs, errors.New("WEBHOOK_*: TIMEOUT 0-30s, MAX_ATTEMPTS 1-20, RETRY_BASE ≥ 1s, WORKERS 1-50, POLL_INTERVAL ≥ 1s"))
	}
	if c.Worker.PaymentExpiryInterval < time.Second {
		errs = append(errs, errors.New("PAYMENT_EXPIRY_INTERVAL minimal 1s"))
	}
	if c.Worker.PaymentExpiryBatch < 1 || c.Worker.PaymentExpiryBatch > 10_000 {
		errs = append(errs, errors.New("PAYMENT_EXPIRY_BATCH harus 1-10000"))
	}
	if c.App.PublicURL != "" {
		if u, err := url.Parse(c.App.PublicURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, errors.New("PUBLIC_APP_URL harus URL absolut http(s):// tanpa query/fragment"))
		}
	}
	if _, port, err := net.SplitHostPort(c.Metrics.Addr); err != nil {
		errs = append(errs, errors.New("METRICS_ADDR harus host:port, mis. 127.0.0.1:9091 atau :9091"))
	} else if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 || p == c.HTTP.Port {
		errs = append(errs, errors.New("METRICS_ADDR: port harus 1-65535 dan beda dengan HTTP_PORT"))
	}
	errs = append(errs, c.HTTP.validateTrustedProxies(c.App.IsProduction())...)
	errs = append(errs, c.Midtrans.validate(c.HTTP.RequestTimeout)...)
	return errors.Join(errs...)
}

func (c HTTPConfig) validateTrustedProxies(production bool) []error {
	var errs []error
	if production && len(c.TrustedProxies) == 0 {
		errs = append(errs, errors.New("TRUSTED_PROXIES wajib diisi di production (CIDR network reverse proxy, mis. 172.18.0.0/16)"))
	}
	for _, p := range c.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err == nil {
			continue
		}
		if _, err := netip.ParseAddr(p); err != nil {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %q bukan IP/CIDR valid", p))
		}
	}
	return errs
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
	if c.FinishURL != "" {
		if u, err := url.Parse(c.FinishURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			errs = append(errs, errors.New("MIDTRANS_FINISH_URL harus URL absolut http(s)://"))
		}
	}
	if c.Timeout <= 0 || c.Timeout >= requestTimeout {
		errs = append(errs, errors.New("MIDTRANS_TIMEOUT harus > 0 dan < HTTP_REQUEST_TIMEOUT"))
	}
	return errs
}
