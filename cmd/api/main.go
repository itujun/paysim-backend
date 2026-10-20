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

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/external/midtrans"
	"github.com/itujun/paysim-backend/internal/external/webhookhttp"
	httphandler "github.com/itujun/paysim-backend/internal/handler/http"
	"github.com/itujun/paysim-backend/internal/middleware"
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

	pool, err := postgres.NewPool(ctx, cfg.Postgres)
	if err != nil {
		return err
	}
	defer pool.Close()

	rdb, err := redis.NewClient(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	defer func() { _ = rdb.Close() }()

	// Wiring dependency: repository → usecase → handler (arah dependency ke dalam).
	tokens := accesstoken.NewManager(cfg.Auth.JWTSecret, cfg.Auth.JWTIssuer, cfg.Auth.AccessTTL)
	secrets, err := secretbox.New(cfg.Webhook.SecretKeyBytes())
	if err != nil {
		return err
	}
	authSvc, err := auth.NewService(auth.Deps{
		Users:         postgres.NewUserRepository(pool),
		RefreshTokens: postgres.NewRefreshTokenRepository(pool),
		Hasher:        password.NewHasher(password.DefaultParams, 0),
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
	router := httphandler.NewRouter(httphandler.RouterDeps{
		Logger:         log,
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
		Tokens:         tokens, // instance yang sama dengan penerbit → secret/issuer/TTL pasti konsisten
		Idempotency: middleware.IdempotencyConfig{
			Store:         redis.NewIdempotencyStore(rdb),
			ProcessingTTL: cfg.Idempotency.ProcessingTTL,
			CompletedTTL:  cfg.Idempotency.CompletedTTL,
		},
		TrustedProxies: cfg.HTTP.TrustedProxies,
		RateLimiter: middleware.NewRateLimiter(middleware.RateLimitConfig{
			Enabled:      cfg.RateLimit.Enabled,
			Store:        redis.NewRateLimiter(rdb),
			Fallback:     memory.NewRateLimiter(nil), // Redis gagal/lambat → batas tetap berlaku per proses
			StoreTimeout: cfg.RateLimit.RedisTimeout,
			Logger:       log,
		}),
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
		worker.Run(ctx, log, worker.PaymentExpiry(paymentSvc, log, cfg.Worker.PaymentExpiryInterval, cfg.Worker.PaymentExpiryBatch))
	})
	deliverer := webhook.NewDeliverer(webhook.DeliveryDeps{
		Repo: postgres.NewWebhookDeliveryRepository(pool),
		Sender: webhookhttp.New(webhookhttp.Config{
			Timeout: cfg.Webhook.Timeout, AllowPrivate: cfg.Webhook.AllowPrivateTargets,
		}),
		Secrets: secrets,
		Policy:  domain.RetryPolicy{MaxAttempts: cfg.Webhook.MaxAttempts, Base: cfg.Webhook.RetryBase, Jitter: 0.2},
		Lease:   cfg.Webhook.Lease(),
	})
	workers.Go(func() {
		worker.Run(ctx, log, worker.WebhookDispatch(deliverer, log, webhookSignal, worker.WebhookDispatchConfig{
			Interval: cfg.Webhook.PollInterval, Workers: cfg.Webhook.Workers, Timeout: cfg.Webhook.RunTimeout(),
		}))
	})

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.HTTP.Port),
		Handler:      router,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("http server started", zap.String("addr", srv.Addr), zap.String("env", cfg.App.Env))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
		close(serverErr)
	}()

	select {
	case err := <-serverErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		log.Info("shutdown signal received, draining connections")
	}

	// Context baru: ctx utama sudah dibatalkan, shutdown butuh tenggat sendiri.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http server shutdown: %w", err)
	}
	log.Info("server stopped gracefully")
	return nil
}
