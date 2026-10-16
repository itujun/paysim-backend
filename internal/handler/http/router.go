// Package http berisi Gin handler, router, dan DTO request/response.
package http

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

type RouterDeps struct {
	Logger         *zap.Logger
	RequestTimeout time.Duration // 0 = tanpa deadline (dipakai di test)
	Health         *HealthHandler
	Auth           *AuthHandler
	Wallet         *WalletHandler
	Webhook        *WebhookHandler
	// SimulatedTopup: daftarkan POST /api/wallet/topup/simulated (ENABLE_SIMULATED_TOPUP).
	// false → route tidak ada sama sekali (404 natural), bukan handler yang menolak.
	SimulatedTopup bool
	Tokens         middleware.TokenVerifier
	// Idempotency: store + TTL untuk endpoint mutasi uang (header Idempotency-Key wajib).
	Idempotency middleware.IdempotencyConfig
}

// Nama endpoint di key Idempotency (idempotency:{user_id}:{endpoint}:{key}) — bagian dari
// reference_id UUIDv5 yang tercatat di ledger, JANGAN diganti setelah dipakai.
const (
	idemTransfer       = "wallet.transfer"
	idemSimulatedTopup = "wallet.topup_simulated"
)

// NewRouter merakit middleware global dan seluruh route API.
// Semua route publik berada di bawah /api agar cocok dengan reverse proxy Caddy.
func NewRouter(d RouterDeps) *gin.Engine {
	r := gin.New()
	r.HandleMethodNotAllowed = true
	r.Use(
		middleware.RequestID(),
		middleware.Logger(d.Logger),
		middleware.Recovery(d.Logger),
	)
	if d.RequestTimeout > 0 {
		r.Use(middleware.Timeout(d.RequestTimeout))
	}

	r.NoRoute(func(c *gin.Context) {
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "Endpoint tidak ditemukan")
	})
	r.NoMethod(func(c *gin.Context) {
		response.Error(c, http.StatusMethodNotAllowed, response.CodeMethodNotAllowed, "Method tidak diizinkan")
	})

	api := r.Group("/api")
	{
		api.GET("/health/live", d.Health.Live)
		api.GET("/health/ready", d.Health.Ready)
		api.GET("/config", newConfigHandler(d).Get)
	}

	authGroup := api.Group("/auth")
	{
		authGroup.POST("/register", d.Auth.RegisterUser)
		authGroup.POST("/register/merchant", d.Auth.RegisterMerchant)
		authGroup.POST("/login", d.Auth.Login)
		authGroup.POST("/refresh", d.Auth.Refresh)
		authGroup.POST("/logout", d.Auth.Logout)
	}

	// Webhook dari pihak ketiga: tanpa access token, diautentikasi signature di payload.
	webhooks := api.Group("/webhooks")
	{
		webhooks.POST("/midtrans", d.Webhook.Midtrans)
	}

	// Semua route di bawah grup ini wajib access token valid. Route per role ditambahkan
	// dengan RequireRole pada sub-grupnya.
	authed := api.Group("", middleware.Auth(d.Tokens))
	{
		authed.GET("/auth/me", d.Auth.Me)
		authed.POST("/auth/logout-all", d.Auth.LogoutAll)
	}

	// Wallet hanya milik role user; saldo merchant punya endpoint sendiri (US5.4).
	walletGroup := authed.Group("/wallet", middleware.RequireRole(domain.RoleUser))
	{
		walletGroup.GET("/balance", d.Wallet.Balance)
		walletGroup.POST("/transfer", middleware.Idempotency(d.Idempotency, idemTransfer), d.Wallet.Transfer)
		walletGroup.POST("/topup", d.Wallet.Topup)
		walletGroup.GET("/topups/:id", d.Wallet.GetTopup)
		walletGroup.GET("/transactions", d.Wallet.ListTransactions)
		if d.SimulatedTopup {
			walletGroup.POST("/topup/simulated", middleware.Idempotency(d.Idempotency, idemSimulatedTopup), d.Wallet.SimulateTopup)
		}
	}

	return r
}
