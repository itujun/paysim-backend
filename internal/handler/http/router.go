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
	Logger *zap.Logger
	// Metrics (opsional): middleware RED Prometheus, dipasang paling luar. nil = tanpa metrik (test).
	Metrics        gin.HandlerFunc
	RequestTimeout time.Duration // 0 = tanpa deadline (dipakai di test)
	Health         *HealthHandler
	Auth           *AuthHandler
	Wallet         *WalletHandler
	Payment        *PaymentHandler
	Merchant       *MerchantHandler
	Refund         *RefundHandler
	Admin          *AdminHandler
	Webhook        *WebhookHandler
	// SimulatedTopup: daftarkan POST /api/wallet/topup/simulated (ENABLE_SIMULATED_TOPUP).
	// false → route tidak ada sama sekali (404 natural), bukan handler yang menolak.
	SimulatedTopup bool
	// APIDocs: daftarkan GET /api/docs/*file — Swagger UI + openapi.json (ENABLE_API_DOCS).
	APIDocs bool
	Tokens  middleware.TokenVerifier
	// Merchants: lookup API key Payment API (middleware.APIKeyAuth).
	Merchants domain.MerchantReader
	// Idempotency: store + TTL untuk endpoint mutasi uang (header Idempotency-Key wajib).
	Idempotency middleware.IdempotencyConfig
	// TrustedProxies: IP/CIDR reverse proxy yang X-Forwarded-For-nya dipercaya (TRUSTED_PROXIES).
	// Kosong = IP klien dari koneksi langsung; header dari klien diabaikan (tidak bisa dipalsukan).
	TrustedProxies []string
	// RateLimiter nil = rate limit mati (test yang tidak menguji limit).
	RateLimiter *middleware.RateLimiter
	RateLimits  RateLimits
}

// RateLimits: batas per endpoint sensitif (config.RateLimitConfig).
type RateLimits struct {
	Register, Login, LoginEmail, Refresh, Logout, Transfer, Topup, SimulatedTopup, PaymentCreate, Checkout, WebhookSecret, APIKey, MerchantSettings, Refund, AdminWrite domain.RateLimit
}

// Nama policy rate limit: bagian key Redis (ratelimit:{nama}:{subjek}) & header RateLimit-Policy.
// Kontrak di rbac_test.go (routePolicy.limits).
const (
	rlRegister       = "auth.register" // user & merchant berbagi jatah per IP
	rlLogin          = "auth.login"
	rlLoginEmail     = "auth.login_email"
	rlRefresh        = "auth.refresh"
	rlLogout         = "auth.logout"
	rlTransfer       = "wallet.transfer"
	rlTopup          = "wallet.topup"
	rlSimulatedTopup = "wallet.topup_simulated"
	rlPaymentCreate  = "payment.create" // per merchant, berbagi antara API key & dashboard
	rlCheckout       = "payment.checkout"
	rlWebhookSecret  = "merchant.webhook_secret" // rotasi secret: jarang, dibatasi ketat
	rlRefund         = "refund.create"           // per merchant, berbagi antara API key & dashboard
	rlAdminWrite     = "admin.write"             // per admin: aksi tulis panel admin
	rlAPIKey         = "merchant.api_key"        // rotasi API key: jarang, dibatasi ketat
	rlMerchantConfig = "merchant.settings"       // ubah callback URL
)

// Nama endpoint di key Idempotency (idempotency:{user_id}:{endpoint}:{key}) — bagian dari
// reference_id UUIDv5 yang tercatat di ledger, JANGAN diganti setelah dipakai.
const (
	idemTransfer       = "wallet.transfer"
	idemSimulatedTopup = "wallet.topup_simulated"
	// Dua route create payment berbagi scope: key yang sama lewat API key atau dashboard =
	// operasi yang sama milik merchant yang sama.
	idemPaymentCreate = "payment.create"
	idemCheckout      = "payment.checkout"
	idemRefund        = "refund.create" // dua pintu refund berbagi scope (seperti create payment)
)

// NewRouter merakit middleware global dan seluruh route API.
// Semua route publik berada di bawah /api agar cocok dengan reverse proxy Caddy.
func NewRouter(d RouterDeps) *gin.Engine {
	r := gin.New()
	r.HandleMethodNotAllowed = true
	// Default Gin mempercayai X-Forwarded-For dari SIAPA PUN → klien bisa memalsukan IP dan lolos
	// rate limit per IP. Hanya proxy terdaftar yang dipercaya; X-Real-IP tidak dipakai (Caddy
	// menulis X-Forwarded-For).
	if err := r.SetTrustedProxies(d.TrustedProxies); err != nil {
		panic("http.NewRouter: TRUSTED_PROXIES: " + err.Error()) // sudah divalidasi config
	}
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	rl := d.RateLimiter
	if rl == nil {
		rl = middleware.NewRateLimiter(middleware.RateLimitConfig{Enabled: false})
	}
	limit := func(name string, l domain.RateLimit, by middleware.RateLimitSubject) gin.HandlerFunc {
		return rl.Limit(middleware.RateLimitRule{Name: name, Limit: l, By: by})
	}
	byIP := func(name string, l domain.RateLimit) gin.HandlerFunc { return limit(name, l, middleware.ByClientIP) }
	byUser := func(name string, l domain.RateLimit) gin.HandlerFunc { return limit(name, l, middleware.ByUser) }
	if d.Metrics != nil {
		r.Use(d.Metrics) // paling luar: panic yang diubah Recovery jadi 500 ikut terukur sebagai 500
	}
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
		if d.APIDocs {
			api.GET("/docs/*file", newDocsHandler())
		}
	}

	authGroup := api.Group("/auth")
	{
		// Limit per IP dipasang sebelum handler → sebelum Argon2 (melindungi semaphore hasher).
		registerLimit := byIP(rlRegister, d.RateLimits.Register)
		authGroup.POST("/register", registerLimit, d.Auth.RegisterUser)
		authGroup.POST("/register/merchant", registerLimit, d.Auth.RegisterMerchant)
		authGroup.POST("/login",
			byIP(rlLogin, d.RateLimits.Login),
			// Per email, hanya kredensial salah (401) yang dihitung: tebakan password ke satu
			// akun dari banyak IP tetap dibatasi, login sukses tidak menghabiskan jatah.
			rl.Limit(middleware.RateLimitRule{
				Name: rlLoginEmail, Limit: d.RateLimits.LoginEmail, By: middleware.ByLoginEmail,
				CountOnly: middleware.CountOnlyStatus(http.StatusUnauthorized),
			}),
			d.Auth.Login)
		authGroup.POST("/refresh", byIP(rlRefresh, d.RateLimits.Refresh), d.Auth.Refresh)
		authGroup.POST("/logout", byIP(rlLogout, d.RateLimits.Logout), d.Auth.Logout)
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
		// Rate limit SEBELUM Idempotency: request yang ditolak tidak mengambil Idempotency-Key.
		walletGroup.POST("/transfer", byUser(rlTransfer, d.RateLimits.Transfer),
			middleware.Idempotency(d.Idempotency, idemTransfer), d.Wallet.Transfer)
		walletGroup.POST("/topup", byUser(rlTopup, d.RateLimits.Topup), d.Wallet.Topup)
		walletGroup.GET("/topups/:id", d.Wallet.GetTopup)
		walletGroup.GET("/transactions", d.Wallet.ListTransactions)
		if d.SimulatedTopup {
			walletGroup.POST("/topup/simulated", byUser(rlSimulatedTopup, d.RateLimits.SimulatedTopup),
				middleware.Idempotency(d.Idempotency, idemSimulatedTopup), d.Wallet.SimulateTopup)
		}
	}

	// Create payment: satu handler, dua pintu masuk. Rate limit & Idempotency sama persis
	// (Principal yang sama), sehingga kuota dan replay tidak bisa diakali dengan pindah jalur.
	createPayment := func(h gin.HandlerFunc) []gin.HandlerFunc {
		return []gin.HandlerFunc{
			byUser(rlPaymentCreate, d.RateLimits.PaymentCreate),
			middleware.Idempotency(d.Idempotency, idemPaymentCreate),
			h,
		}
	}
	// Payment API server-to-server: API key merchant (Authorization: Bearer psk_...), bukan JWT.
	// Refund: satu handler, dua pintu (sama dengan create payment).
	createRefund := func(h gin.HandlerFunc) []gin.HandlerFunc {
		return []gin.HandlerFunc{
			byUser(rlRefund, d.RateLimits.Refund),
			middleware.Idempotency(d.Idempotency, idemRefund),
			h,
		}
	}
	paymentsAPI := api.Group("/payments", middleware.APIKeyAuth(d.Merchants))
	{
		paymentsAPI.POST("", createPayment(d.Payment.Create)...)
		paymentsAPI.POST("/:id/refund", createRefund(d.Refund.Create)...)
	}
	// Checkout invoice oleh user (JWT): halaman bayar + bayar dengan saldo wallet. Terpisah dari
	// grup /payments (API key) — path sama, autentikasi berbeda per route.
	userOnly := middleware.RequireRole(domain.RoleUser)
	authed.GET("/payments/:id", userOnly, d.Payment.GetCheckout)
	authed.POST("/payments/:id/pay", userOnly, byUser(rlCheckout, d.RateLimits.Checkout),
		middleware.Idempotency(d.Idempotency, idemCheckout), d.Payment.Checkout)

	// Dashboard merchant (JWT): API key tidak boleh ada di browser.
	merchantGroup := authed.Group("/merchant", middleware.RequireRole(domain.RoleMerchant))
	{
		merchantGroup.GET("/profile", d.Payment.MerchantProfile)
		merchantGroup.GET("/payments", d.Payment.ListMerchantPayments)
		merchantGroup.GET("/refunds", d.Refund.List)
		merchantGroup.POST("/payments", createPayment(d.Payment.CreateFromDashboard)...)
		merchantGroup.POST("/payments/:id/refund", createRefund(d.Refund.CreateFromDashboard)...)
		merchantGroup.POST("/webhook-secret/rotate", byUser(rlWebhookSecret, d.RateLimits.WebhookSecret),
			d.Merchant.RotateWebhookSecret)
		merchantGroup.POST("/api-key/rotate", byUser(rlAPIKey, d.RateLimits.APIKey), d.Merchant.RotateAPIKey)
		merchantGroup.PATCH("/callback-url", byUser(rlMerchantConfig, d.RateLimits.MerchantSettings),
			d.Merchant.UpdateCallbackURL)
	}

	// Panel admin (US5.1/5.2/5.5): hanya role admin. Baca tanpa rate limit; tulis dibatasi per admin.
	adminGroup := authed.Group("/admin", middleware.RequireRole(domain.RoleAdmin))
	{
		adminWrite := byUser(rlAdminWrite, d.RateLimits.AdminWrite)
		adminGroup.GET("/users", d.Admin.ListAccounts)
		adminGroup.PATCH("/users/:id/status", adminWrite, d.Admin.SetUserStatus)
		adminGroup.GET("/transactions", d.Admin.ListTransactions)
		adminGroup.GET("/webhooks", d.Admin.ListWebhooks)
		adminGroup.POST("/webhooks/:id/retry", adminWrite, d.Admin.RetryWebhook)
		adminGroup.GET("/refunds", d.Admin.ListRefunds)
	}

	return r
}
