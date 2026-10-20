package http

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

func uniformLimits(l domain.RateLimit) *RateLimits {
	return &RateLimits{Register: l, Login: l, LoginEmail: l, Refresh: l, Logout: l, Transfer: l, Topup: l, SimulatedTopup: l, PaymentCreate: l, Checkout: l, WebhookSecret: l, APIKey: l, MerchantSettings: l, Refund: l, AdminWrite: l}
}

// policiesOf: nama policy dari header RateLimit-Policy (`"nama";q=..;w=..`), urut sesuai chain.
func policiesOf(h http.Header) []string {
	var out []string
	for _, v := range h.Values(middleware.HeaderRateLimitPolicy) {
		name, _, _ := strings.Cut(v, ";")
		out = append(out, strings.Trim(name, `"`))
	}
	return out
}

// TestRateLimit_EveryRouteHasPolicy: kontrak routePolicy.limits. Setiap route wajib memilih
// limit ATAU exempt beralasan, dan rule yang benar-benar terpasang (dibaca dari header
// RateLimit-Policy request sungguhan, sebagai pemanggil yang lolos Auth/RBAC) wajib sama persis.
func TestRateLimit_EveryRouteHasPolicy(t *testing.T) {
	for cfgName, opts := range routerConfigs {
		t.Run(cfgName, func(t *testing.T) {
			opts.rateLimits = uniformLimits(domain.RateLimit{Limit: 1000, Period: time.Hour})
			app := newTestAppWith(t, opts)
			for _, route := range registeredRoutes(t, app.router) {
				policy, ok := routePolicy[route]
				if !ok {
					continue // dilaporkan TestRBAC_EveryRouteHasPolicy
				}
				if (len(policy.limits) == 0) == (policy.exempt == "") {
					t.Errorf("%s: isi tepat salah satu — limited(...) atau exemptLimit(\"alasan\")", route)
					continue
				}
				method, path, _ := strings.Cut(route, " ")
				req := httptest.NewRequest(method, path, strings.NewReader(`{"email":"rl@mail.com","password":"x"}`))
				req.Header.Set("Content-Type", "application/json")
				switch {
				case policy.public:
				case policy.apiKey:
					req.Header.Set("Authorization", "Bearer "+app.merchantAPIKey(t))
				default:
					role := domain.RoleUser
					if len(policy.roles) > 0 {
						role = policy.roles[0]
					}
					tok, _, _ := app.tokens.Issue(uuid.Must(uuid.NewV7()), string(role))
					req.Header.Set("Authorization", "Bearer "+tok)
				}
				w := httptest.NewRecorder()
				app.router.ServeHTTP(w, req)
				if got := policiesOf(w.Header()); !slices.Equal(got, policy.limits) {
					t.Errorf("%s: rate limit terpasang %q; routePolicy %q (status %d)", route, got, policy.limits, w.Code)
				}
			}
		})
	}
}

// fakeClock: jam limiter yang bisa dimajukan test (jatah pulih tanpa time.Sleep).
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func sendFrom(app *testApp, remote, xff, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remote
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	app.router.ServeHTTP(w, req)
	return w
}

// X-Forwarded-For hanya dipercaya dari TRUSTED_PROXIES. Klien langsung yang mengirim header
// palsu tetap dibatasi per IP koneksinya; di belakang proxy, tiap klien punya jatah sendiri.
func TestRateLimit_TrustedProxies(t *testing.T) {
	limits := uniformLimits(domain.RateLimit{Limit: 2, Period: time.Hour})
	body := `{"email":"x@mail.com","password":"salah1234"}`

	t.Run("tanpa proxy tepercaya: XFF palsu diabaikan", func(t *testing.T) {
		app := newTestAppWith(t, appOptions{rateLimits: limits})
		var last int
		for i := range 3 {
			last = sendFrom(app, "198.51.100.9:4000", "203.0.113."+string(rune('1'+i)), "/api/auth/refresh", body).Code
		}
		if last != http.StatusTooManyRequests {
			t.Fatalf("request ke-3 dengan XFF berganti: %d; want 429 (IP koneksi yang dihitung)", last)
		}
	})

	t.Run("di belakang proxy: IP klien dari XFF", func(t *testing.T) {
		app := newTestAppWith(t, appOptions{rateLimits: limits, trustedProxies: []string{"10.0.0.0/8"}})
		for range 2 {
			sendFrom(app, "10.0.0.2:4000", "203.0.113.1", "/api/auth/refresh", body)
		}
		if w := sendFrom(app, "10.0.0.2:4000", "203.0.113.1", "/api/auth/refresh", body); w.Code != http.StatusTooManyRequests {
			t.Errorf("klien sama lewat proxy: %d; want 429", w.Code)
		}
		if w := sendFrom(app, "10.0.0.2:4000", "203.0.113.2", "/api/auth/refresh", body); w.Code == http.StatusTooManyRequests {
			t.Error("klien lain lewat proxy yang sama ikut terblokir (semua klien terlihat ber-IP proxy)")
		}
		// Klien memalsukan XFF berantai lewat proxy: yang dipakai IP paling kanan yang tidak
		// tepercaya (ditambahkan proxy kita), bukan isian klien di kiri.
		for i := range 3 {
			sendFrom(app, "10.0.0.2:4000", "1.1.1."+string(rune('1'+i))+", 203.0.113.3", "/api/auth/refresh", body)
		}
		if w := sendFrom(app, "10.0.0.2:4000", "9.9.9.9, 203.0.113.3", "/api/auth/refresh", body); w.Code != http.StatusTooManyRequests {
			t.Errorf("XFF berantai palsu: %d; want 429", w.Code)
		}
	})
}

// 429 lewat router asli: format error, Retry-After, dan jatah pulih seiring waktu.
func TestRateLimit_TransferThroughRouter(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_000, 0)}
	app := newTestAppWith(t, appOptions{
		rateLimits: uniformLimits(domain.RateLimit{Limit: 1, Period: time.Minute}),
		rateClock:  clock.Now,
	})
	_, _, tok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	body := transferBody(ani.ID, `"1000"`)

	if w := postTransferKey(t, app.router, tok, uuid.NewString(), body); w.Code != http.StatusCreated {
		t.Fatalf("transfer pertama: %d %s", w.Code, w.Body)
	}
	key := uuid.NewString()
	w := postTransferKey(t, app.router, tok, key, body)
	if w.Code != http.StatusTooManyRequests || errorCode(t, w) != response.CodeRateLimited || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("transfer kedua: %d %s Retry-After=%q; want 429 RATE_LIMITED 60", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
	// Ditolak sebelum Idempotency: key yang sama dipakai lagi setelah jatah pulih diproses
	// sebagai operasi baru (bukan 409/replay 429).
	clock.Add(time.Minute)
	w = postTransferKey(t, app.router, tok, key, body)
	if w.Code != http.StatusCreated || w.Header().Get(middleware.HeaderIdempotentReplayed) != "" {
		t.Fatalf("key sama setelah pulih: %d replayed=%q; want 201 baru", w.Code, w.Header().Get(middleware.HeaderIdempotentReplayed))
	}
}

// Login: 10 sukses dari banyak IP tidak menghabiskan jatah email; kegagalan dari IP berbeda-beda
// tetap terkumpul per email (brute-force terdistribusi).
func TestRateLimit_LoginPerEmailAcrossIPs(t *testing.T) {
	limits := uniformLimits(domain.RateLimit{Limit: 100, Period: time.Minute})
	limits.LoginEmail = domain.RateLimit{Limit: 3, Period: 15 * time.Minute}
	app := newTestAppWith(t, appOptions{rateLimits: limits})
	if w := sendFrom(app, "198.51.100.1:1", "", "/api/auth/register", `{"email":"budi@mail.com","password":"rahasia123"}`); w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	ok := `{"email":"budi@mail.com","password":"rahasia123"}`
	bad := `{"email":"Budi@Mail.com","password":"salah12345"}`
	for i := range 5 {
		if w := sendFrom(app, "198.51.100.1:1", "", "/api/auth/login", ok); w.Code != http.StatusOK {
			t.Fatalf("login sukses ke-%d: %d", i+1, w.Code)
		}
	}
	for i := range 3 {
		ip := "203.0.113." + string(rune('1'+i)) + ":1"
		if w := sendFrom(app, ip, "", "/api/auth/login", bad); w.Code != http.StatusUnauthorized {
			t.Fatalf("gagal ke-%d: %d", i+1, w.Code)
		}
	}
	w := sendFrom(app, "203.0.113.9:1", "", "/api/auth/login", ok)
	if w.Code != http.StatusTooManyRequests || errorCode(t, w) != response.CodeRateLimited {
		t.Fatalf("setelah 3 gagal dari 3 IP: %d %s; want 429", w.Code, w.Body)
	}
}
