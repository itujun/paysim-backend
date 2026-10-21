package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/usecase/admin"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
	"github.com/itujun/paysim-backend/internal/usecase/merchant"
	"github.com/itujun/paysim-backend/internal/usecase/payment"
	"github.com/itujun/paysim-backend/internal/usecase/refund"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
	"github.com/itujun/paysim-backend/pkg/password"
	"github.com/itujun/paysim-backend/pkg/secretbox"
)

// testApp merakit aplikasi ASLI (router, middleware, handler, usecase, JWT, Argon2) di atas
// repository in-memory — satu-satunya bagian yang diganti adalah database.
type testApp struct {
	router  http.Handler
	users   *memory.UserRepository
	ledger  *memory.Ledger // store wallet bersama: wallet hasil register ada di sini
	refresh *memory.RefreshTokenRepository
	tokens  *accesstoken.Manager
	gateway *stubGateway             // pengganti Midtrans; satu-satunya I/O eksternal
	idem    *memory.IdempotencyStore // pengganti Redis
	logs    *observer.ObservedLogs
	secrets *secretbox.Box // cipher secret webhook (test membuka secret tersimpan)
}

// appOptions: konfigurasi router yang berbeda antar deployment (feature flag).
type appOptions struct {
	simulatedTopup bool // ENABLE_SIMULATED_TOPUP
	apiDocs        bool // ENABLE_API_DOCS
	// rateLimits nil = rate limit mati (default test: banyak login dari IP yang sama).
	rateLimits     *RateLimits
	rateClock      func() time.Time // jam limiter memory (nil = time.Now)
	trustedProxies []string
	publicURL      string // PUBLIC_APP_URL (checkout_url)
}

// newTestApp: semua fitur opsional menyala (routePolicy lengkap).
func newTestApp(t *testing.T) *testApp {
	t.Helper()
	return newTestAppWith(t, appOptions{simulatedTopup: true, apiDocs: true})
}

func newTestAppWith(t *testing.T, opts appOptions) *testApp {
	t.Helper()
	ledger := memory.NewLedger()
	users := memory.NewUserRepository(ledger)
	refresh := memory.NewRefreshTokenRepository(users)
	tokens := accesstoken.NewManager("0123456789abcdef0123456789abcdef", "paysim", 15*time.Minute)
	// Argon2 asli dengan parameter ringan agar test cepat; format & alurnya identik production.
	hasher := password.NewHasher(password.Params{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}, 0)

	gateway := &stubGateway{}
	idem := memory.NewIdempotencyStore(nil)
	logCore, logs := observer.New(zap.DebugLevel)
	walletSvc := wallet.NewService(wallet.Deps{Wallets: ledger, Transactions: ledger, Tx: ledger, Topups: ledger.Topups(), Gateway: gateway})

	paymentSvc := payment.NewService(payment.Deps{
		Merchants: ledger.Merchants(), Payments: ledger.PaymentRequests(), Wallets: ledger, Tx: ledger,
	},
		payment.Config{})

	secrets, err := secretbox.New(bytes.Repeat([]byte{9}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	merchantSvc := merchant.NewService(merchant.Deps{Merchants: ledger.Merchants(), Settings: ledger.Merchants(), Secrets: secrets},
		merchant.Config{RequireHTTPSCallback: true})
	svc, err := auth.NewService(auth.Deps{Users: users, RefreshTokens: refresh, Hasher: hasher, Tokens: tokens, Secrets: secrets},
		auth.Config{RefreshTTL: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var limiter *middleware.RateLimiter
	var limits RateLimits
	if opts.rateLimits != nil {
		limits = *opts.rateLimits
		limiter = middleware.NewRateLimiter(middleware.RateLimitConfig{
			Enabled: true, Store: memory.NewRateLimiter(opts.rateClock), Fallback: memory.NewRateLimiter(opts.rateClock),
			StoreTimeout: time.Second,
		})
	}
	return &testApp{
		router: NewRouter(RouterDeps{
			TrustedProxies: opts.trustedProxies,
			RateLimiter:    limiter,
			RateLimits:     limits,
			Logger:         zap.New(logCore),
			Health:         NewHealthHandler(nil),
			Auth:           NewAuthHandler(svc, CookieConfig{Secure: true}),
			Wallet:         NewWalletHandler(walletSvc),
			Payment:        NewPaymentHandler(paymentSvc, opts.publicURL),
			Merchant:       NewMerchantHandler(merchantSvc),
			Refund:         NewRefundHandler(refund.NewService(refund.Deps{Merchants: ledger.Merchants(), Refunds: ledger.Refunds(), Tx: ledger})),
			Admin:          NewAdminHandler(admin.NewService(admin.Deps{Users: users, Accounts: users, Reader: users, Refunds: ledger.Refunds()}), zap.New(logCore)),
			Merchants:      ledger.Merchants(),
			Webhook:        NewWebhookHandler(walletSvc),
			SimulatedTopup: opts.simulatedTopup,
			APIDocs:        opts.apiDocs,
			Tokens:         tokens,
			Idempotency: middleware.IdempotencyConfig{
				Store: idem, ProcessingTTL: time.Minute, CompletedTTL: 24 * time.Hour,
			},
		}),
		users: users, ledger: ledger, refresh: refresh, tokens: tokens, gateway: gateway, idem: idem, logs: logs,
		secrets: secrets,
	}
}

// client adalah "browser" mini: HTTPS + cookie jar, sehingga Secure/Path/Max-Age
// benar-benar dipatuhi seperti di browser — bukan sekadar header yang dicek.
type client struct {
	t      *testing.T
	http   *http.Client
	base   string
	access string // access token terakhir (dari login/refresh)
}

func (a *testApp) newClient(t *testing.T) *client {
	t.Helper()
	srv := httptest.NewTLSServer(a.router)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	hc := srv.Client()
	hc.Jar = jar
	return &client{t: t, http: hc, base: srv.URL}
}

type apiResponse struct {
	status int
	body   map[string]any
	header http.Header
}

func (r apiResponse) errCode() string {
	if e, ok := r.body["error"].(map[string]any); ok {
		code, _ := e["code"].(string)
		return code
	}
	return ""
}

// do mengirim request; bearer=true menyertakan access token terakhir.
func (c *client) do(method, path string, body any, bearer bool) apiResponse {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer {
		req.Header.Set("Authorization", "Bearer "+c.access)
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()

	out := apiResponse{status: res.StatusCode, header: res.Header}
	_ = json.NewDecoder(res.Body).Decode(&out.body) // 204 → body kosong, abaikan
	if tok, ok := out.body["access_token"].(string); ok {
		c.access = tok
	}
	return out
}

// refreshCookie: nilai cookie refresh yang AKAN dikirim jar ke path tsb ("" = tidak dikirim).
func (c *client) refreshCookie(path string) string {
	u, _ := url.Parse(c.base + path)
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == refreshCookieName {
			return ck.Value
		}
	}
	return ""
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
