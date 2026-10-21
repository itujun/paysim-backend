package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/external/midtrans"
	"github.com/itujun/paysim-backend/internal/external/webhookhttp"
	httphandler "github.com/itujun/paysim-backend/internal/handler/http"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/observability"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/redis"
	"github.com/itujun/paysim-backend/internal/usecase/admin"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
	"github.com/itujun/paysim-backend/internal/usecase/merchant"
	"github.com/itujun/paysim-backend/internal/usecase/payment"
	"github.com/itujun/paysim-backend/internal/usecase/refund"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
	"github.com/itujun/paysim-backend/internal/usecase/webhook"
	"github.com/itujun/paysim-backend/internal/worker"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
	"github.com/itujun/paysim-backend/pkg/logger"
	"github.com/itujun/paysim-backend/pkg/password"
	"github.com/itujun/paysim-backend/pkg/secretbox"
)

// version: sha commit image (Dockerfile: -ldflags "-X main.version=…"); build lokal = "dev".
// Dicatat saat startup agar log menunjukkan versi persis yang sedang berjalan.
var version = "dev"

// Info umum OpenAPI (swag). Spec dihasilkan `make docs` ke internal/apidocs; kecocokan route ⇔
// spec dikunci TestAPIDocs_* di internal/handler/http.
//
//	@title			PaySim API
//	@version		1.0
//	@description	Simulasi payment gateway & e-wallet (portofolio).
//	@description
//	@description	**Konvensi**
//	@description	- Uang selalu **string desimal** 2 digit (`"150000.00"`), di request maupun response — number JSON ditolak 400.
//	@description	- Response resource dibungkus `{ "data": ... }` (daftar: `+ "meta": { "next_cursor" }`, keyset — cursor opaque). Endpoint `/auth/*` mengembalikan objek langsung.
//	@description	- Error selalu `{ "error": { "code": "KODE_ERROR", "message": "..." } }`; bedakan kasus lewat `code`, bukan `message`.
//	@description	- Waktu RFC3339 UTC. Filter `from`/`to` wajib RFC3339 dengan offset; `from` inklusif, `to` eksklusif.
//	@description	- Mutasi uang wajib header `Idempotency-Key` (UUID baru per aksi, dipakai ulang saat retry): key sama + payload beda → 422 `IDEMPOTENCY_KEY_REUSED`, masih diproses → 409 `IDEMPOTENCY_IN_PROGRESS`, hasil yang diputar ulang membawa header `Idempotent-Replayed: true`.
//	@description	- Rate limit → 429 `RATE_LIMITED` + `Retry-After` (detik); header `RateLimit-Policy` menyebut policy yang berlaku.
//	@description
//	@description	**Autentikasi**
//	@description	- `BearerAuth`: access token JWT 15 menit dari `/auth/login` / `/auth/refresh`. Expired → 401 `ACCESS_TOKEN_EXPIRED` (cukup refresh).
//	@description	- Refresh token: cookie httpOnly `paysim_refresh` (`Path=/api/auth`, `SameSite=Strict`) — dikirim browser otomatis, tidak bisa diisi lewat Swagger UI.
//	@description	- `MerchantAPIKey`: Payment API server-to-server, `Authorization: Bearer psk_…` (tampil sekali saat register/rotasi). Jangan dipakai di browser.
//	@description
//	@description				**Webhook ke merchant**: header `PaySim-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>." + body)>` dan `PaySim-Event-Id` (dedupe, pengiriman at-least-once).
//	@BasePath					/api
//
//	@tag.name					Auth
//	@tag.description			Registrasi, login, rotasi refresh token (cookie), logout.
//	@tag.name					Wallet
//	@tag.description			Role user: saldo, top-up (Midtrans / simulasi), transfer P2P, riwayat.
//	@tag.name					Checkout
//	@tag.description			Role user: halaman bayar invoice (`checkout_url`) dan bayar dengan saldo.
//	@tag.name					Payment API
//	@tag.description			Server-to-server merchant (API key): buat invoice & refund.
//	@tag.name					Merchant
//	@tag.description			Dashboard merchant (JWT): invoice, refund, saldo, kredensial, callback.
//	@tag.name					Admin
//	@tag.description			Panel admin: ledger, webhook, refund, akun.
//	@tag.name					Webhooks
//	@tag.description			Notifikasi masuk dari payment gateway (Midtrans).
//	@tag.name					Config
//	@tag.description			Fitur opsional yang menyala di deployment ini.
//	@tag.name					Health
//	@tag.description			Probe orkestrator.
//
//	@securityDefinitions.apikey	BearerAuth
//	@in							header
//	@name						Authorization
//	@description				Access token JWT: `Bearer <access_token>`.
//
//	@securityDefinitions.apikey	MerchantAPIKey
//	@in							header
//	@name						Authorization
//	@description				API key merchant: `Bearer psk_…`.
func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log, err := logger.New(cfg.App.LogLevel, cfg.App.IsProduction())
	if err != nil {
		return err
	}
	defer func() { _ = log.Sync() }()
	for _, w := range cfg.Warnings() {
		log.Warn("konfigurasi berisiko", zap.String("detail", w))
	}

	// Context utama: dibatalkan saat SIGINT/SIGTERM. Worker (Fase 2) ikut terikat ke sini.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Metrik (T4.4): satu registry; komponen lain hanya menerima hook/tracer/decorator.
	metrics := observability.New()
	redis.SetLogger(log) // log internal go-redis → zap (sebelum client dibuat)

	pool, err := postgres.NewPool(ctx, cfg.Postgres, postgres.WithTracer(metrics.PGTracer()))
	if err != nil {
		return err
	}
	defer pool.Close()
	metrics.RegisterPGPool(pool.Stat)

	rdb, err := redis.NewClient(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	defer func() { _ = rdb.Close() }()
	rdb.AddHook(metrics.RedisHook())
	metrics.RegisterRedisPool(rdb.PoolStats)

	// Wiring dependency: repository → usecase → handler (arah dependency ke dalam).
	tokens := accesstoken.NewManager(cfg.Auth.JWTSecret, cfg.Auth.JWTIssuer, cfg.Auth.AccessTTL)
	secrets, err := secretbox.New(cfg.Webhook.SecretKeyBytes())
	if err != nil {
		return err
	}
	hasher := password.NewHasher(password.DefaultParams, 0, password.WithWaitObserver(metrics.HashWaitObserver()))
	metrics.RegisterHasher(hasher)
	authSvc, err := auth.NewService(auth.Deps{
		Users:         postgres.NewUserRepository(pool),
		RefreshTokens: postgres.NewRefreshTokenRepository(pool),
		Hasher:        hasher,
		Tokens:        tokens,
		Secrets:       secrets,
	}, auth.Config{
		RequireHTTPSCallback: cfg.App.IsProduction(),
		RefreshTTL:           cfg.Auth.RefreshTTL,
	})
	if err != nil {
		return err
	}

	walletSvc := wallet.NewService(wallet.Deps{
		Wallets:      postgres.NewWalletReader(pool),
		Transactions: postgres.NewTransactionReader(pool),
		Tx:           postgres.NewTxManager(pool),
		Topups:       postgres.NewTopupRepository(pool),
		Gateway: midtrans.New(midtrans.Config{
			ServerKey:       cfg.Midtrans.ServerKey,
			Production:      cfg.Midtrans.IsProduction(),
			NotificationURL: cfg.Midtrans.NotificationURL,
			FinishURL:       cfg.Midtrans.FinishURL,
			Timeout:         cfg.Midtrans.Timeout,
		}),
	})

	merchants := postgres.NewMerchantRepository(pool)
	webhookSignal := worker.NewSignal() // checkout membangunkan dispatcher setelah COMMIT
	paymentSvc := payment.NewService(payment.Deps{
		Notifier:  webhookSignal,
		Merchants: merchants,
		Payments:  postgres.NewPaymentRequestRepository(pool),
		Wallets:   postgres.NewWalletReader(pool),
		Tx:        postgres.NewTxManager(pool),
	}, payment.Config{RequireHTTPSCallback: cfg.App.IsProduction()})

	refundSvc := refund.NewService(refund.Deps{Merchants: merchants, Refunds: postgres.NewRefundRepository(pool), Tx: postgres.NewTxManager(pool), Notifier: webhookSignal})
	merchantSvc := merchant.NewService(merchant.Deps{Merchants: merchants, Settings: merchants, Secrets: secrets},
		merchant.Config{RequireHTTPSCallback: cfg.App.IsProduction()})

	if cfg.App.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}
	rateLimiter := middleware.NewRateLimiter(middleware.RateLimitConfig{
		Enabled:      cfg.RateLimit.Enabled,
		Store:        redis.NewRateLimiter(rdb),
		Fallback:     memory.NewRateLimiter(nil), // Redis gagal/lambat → batas tetap berlaku per proses
		StoreTimeout: cfg.RateLimit.RedisTimeout,
		Logger:       log,
	})
	metrics.RegisterRateLimiter(rateLimiter.Degraded)
	router := httphandler.NewRouter(httphandler.RouterDeps{
		Logger:         log,
		Metrics:        metrics.HTTP(),
		RequestTimeout: cfg.HTTP.RequestTimeout,
		Health: httphandler.NewHealthHandler(map[string]httphandler.Pinger{
			"postgres": pool,
			"redis":    rdb,
		}),
		Auth:     httphandler.NewAuthHandler(authSvc, httphandler.CookieConfig{Secure: cfg.App.SecureCookies()}),
		Wallet:   httphandler.NewWalletHandler(walletSvc),
		Payment:  httphandler.NewPaymentHandler(paymentSvc, cfg.App.PublicURL),
		Merchant: httphandler.NewMerchantHandler(merchantSvc),
		Refund:   httphandler.NewRefundHandler(refundSvc),
		Admin: httphandler.NewAdminHandler(admin.NewService(admin.Deps{
			Users: postgres.NewUserRepository(pool), Accounts: postgres.NewUserRepository(pool),
			Reader: postgres.NewAdminRepository(pool), Refunds: postgres.NewRefundRepository(pool), Notifier: webhookSignal,
		}), log),
		Merchants:      merchants,
		Webhook:        httphandler.NewWebhookHandler(walletSvc),
		SimulatedTopup: cfg.Features.SimulatedTopup,
		APIDocs:        cfg.Features.APIDocs,
		Tokens:         tokens, // instance yang sama dengan penerbit → secret/issuer/TTL pasti konsisten
		Idempotency: middleware.IdempotencyConfig{
			Store:         redis.NewIdempotencyStore(rdb),
			ProcessingTTL: cfg.Idempotency.ProcessingTTL,
			CompletedTTL:  cfg.Idempotency.CompletedTTL,
		},
		TrustedProxies: cfg.HTTP.TrustedProxies,
		RateLimiter:    rateLimiter,
		RateLimits: httphandler.RateLimits{
			Register:         domain.RateLimit(cfg.RateLimit.Register),
			Login:            domain.RateLimit(cfg.RateLimit.Login),
			LoginEmail:       domain.RateLimit(cfg.RateLimit.LoginEmail),
			Refresh:          domain.RateLimit(cfg.RateLimit.Refresh),
			Logout:           domain.RateLimit(cfg.RateLimit.Logout),
			Transfer:         domain.RateLimit(cfg.RateLimit.Transfer),
			Topup:            domain.RateLimit(cfg.RateLimit.Topup),
			SimulatedTopup:   domain.RateLimit(cfg.RateLimit.SimulatedTopup),
			PaymentCreate:    domain.RateLimit(cfg.RateLimit.PaymentCreate),
			Checkout:         domain.RateLimit(cfg.RateLimit.Checkout),
			WebhookSecret:    domain.RateLimit(cfg.RateLimit.WebhookSecret),
			Refund:           domain.RateLimit(cfg.RateLimit.Refund),
			AdminWrite:       domain.RateLimit(cfg.RateLimit.AdminWrite),
			APIKey:           domain.RateLimit(cfg.RateLimit.APIKey),
			MerchantSettings: domain.RateLimit(cfg.RateLimit.MerchantSettings),
		},
	})

	// Worker latar belakang terikat ctx utama. Saat keluar (shutdown maupun error server): batalkan
	// ctx lalu tunggu putaran yang sedang berjalan selesai — SEBELUM pool DB ditutup (defer LIFO).
	var workers sync.WaitGroup
	defer func() {
		stop()
		workers.Wait()
	}()
	workers.Go(func() {
		worker.Run(ctx, log, metrics.InstrumentJob(
			worker.PaymentExpiry(paymentSvc, log, cfg.Worker.PaymentExpiryInterval, cfg.Worker.PaymentExpiryBatch)))
	})
	webhookRepo := postgres.NewWebhookDeliveryRepository(pool)
	metrics.RegisterWebhookBacklog(func(ctx context.Context) (observability.WebhookBacklog, error) {
		b, err := webhookRepo.Backlog(ctx, time.Now())
		return observability.WebhookBacklog(b), err
	})
	deliverer := webhook.NewDeliverer(webhook.DeliveryDeps{
		Repo: metrics.WebhookRepo(webhookRepo),
		Sender: metrics.WebhookSender(webhookhttp.New(webhookhttp.Config{
			Timeout: cfg.Webhook.Timeout, AllowPrivate: cfg.Webhook.AllowPrivateTargets,
		})),
		Secrets: secrets,
		Policy:  domain.RetryPolicy{MaxAttempts: cfg.Webhook.MaxAttempts, Base: cfg.Webhook.RetryBase, Jitter: 0.2},
		Lease:   cfg.Webhook.Lease(),
	})
	workers.Go(func() {
		worker.Run(ctx, log, metrics.InstrumentJob(worker.WebhookDispatch(deliverer, log, webhookSignal, worker.WebhookDispatchConfig{
			Interval: cfg.Webhook.PollInterval, Workers: cfg.Webhook.Workers, Timeout: cfg.Webhook.RunTimeout(),
		})))
	})

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.HTTP.Port),
		Handler:      router,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}

	// Listener metrik terpisah (METRICS_ADDR): tidak lewat router publik — tanpa rate limit/log
	// request, tetap bisa di-scrape saat API penuh, dan tidak pernah diteruskan reverse proxy.
	metricsSrv := metrics.Server(cfg.Metrics.Addr)

	serverErr := make(chan error, 2)
	serve := func(name string, s *http.Server) {
		log.Info(name+" server started", zap.String("addr", s.Addr), zap.String("env", cfg.App.Env), zap.String("version", version))
		if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- fmt.Errorf("%s server: %w", name, err)
		}
	}
	go serve("http", srv)
	go serve("metrics", metricsSrv)

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received, draining connections")
	}

	// Context baru: ctx utama sudah dibatalkan, shutdown butuh tenggat sendiri. Metrik ditutup
	// terakhir agar scrape selama draining masih melihat request yang sedang diselesaikan.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	defer func() { _ = metricsSrv.Shutdown(shutdownCtx) }()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http server shutdown: %w", err)
	}
	log.Info("server stopped gracefully")
	return nil
}
