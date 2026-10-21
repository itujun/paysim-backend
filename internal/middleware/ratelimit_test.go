package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

var twoPerHour = domain.RateLimit{Limit: 2, Period: time.Hour}

// rlHarness: router dengan tiga rule (per IP, per user, per email login) di depan handler yang
// menghitung eksekusi dan membalas status dari ?code= (default 200).
type rlHarness struct {
	rl     *RateLimiter
	router *gin.Engine
	calls  atomic.Int32
	logs   *observer.ObservedLogs
	emails chan string // email yang terbaca handler (body tetap utuh setelah middleware)
}

func newRLHarness(t *testing.T, cfg RateLimitConfig) *rlHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	core, logs := observer.New(zapcore.DebugLevel)
	cfg.Logger = zap.New(core)
	if cfg.Fallback == nil {
		cfg.Fallback = memory.NewRateLimiter(nil)
	}
	if cfg.StoreTimeout == 0 {
		cfg.StoreTimeout = 100 * time.Millisecond
	}
	h := &rlHarness{logs: logs, emails: make(chan string, 100)}
	rl := NewRateLimiter(cfg)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if u := c.GetHeader("X-User"); u != "" {
			c.Set(principalKey, Principal{UserID: uuid.MustParse(u), Role: domain.RoleUser})
		}
	})
	handler := func(c *gin.Context) {
		h.calls.Add(1)
		if c.Query("slow") != "" {
			time.Sleep(30 * time.Millisecond) // setara Argon2: request serentak benar-benar tumpang-tindih
		}
		code := http.StatusOK
		if c.Query("code") == "401" {
			code = http.StatusUnauthorized
		}
		var body struct {
			Email string `json:"email"`
		}
		if c.Request.URL.Path == "/login" {
			_ = c.ShouldBindJSON(&body)
			h.emails <- body.Email
		}
		c.Status(code)
	}
	r.POST("/ip", rl.Limit(RateLimitRule{Name: "t.ip", Limit: twoPerHour, By: ByClientIP}), handler)
	r.POST("/user", rl.Limit(RateLimitRule{Name: "t.user", Limit: twoPerHour, By: ByUser}), handler)
	r.POST("/login", rl.Limit(RateLimitRule{
		Name: "t.email", Limit: twoPerHour, By: ByLoginEmail, CountOnly: CountOnlyStatus(http.StatusUnauthorized),
	}), handler)
	h.router, h.rl = r, rl
	return h
}

type rlReq struct {
	path, remote, user, body, query string
	ctx                             context.Context
}

func (h *rlHarness) send(t *testing.T, q rlReq) *httptest.ResponseRecorder {
	t.Helper()
	if q.ctx == nil {
		q.ctx = context.Background()
	}
	req := httptest.NewRequestWithContext(q.ctx, http.MethodPost, q.path+q.query, strings.NewReader(q.body))
	req.Header.Set("Content-Type", "application/json")
	if q.remote != "" {
		req.RemoteAddr = q.remote
	}
	if q.user != "" {
		req.Header.Set("X-User", q.user)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var env response.ErrorEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env.Error.Code
}

func TestRateLimit_DeniesAfterLimitWithHeaders(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	for i, wantRemaining := range []string{"r=1", "r=0"} {
		w := h.send(t, rlReq{path: "/ip"})
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status %d", i+1, w.Code)
		}
		if got := w.Header().Get(HeaderRateLimitPolicy); got != `"t.ip";q=2;w=3600` {
			t.Errorf("RateLimit-Policy = %q", got)
		}
		if got := w.Header().Get(HeaderRateLimit); !strings.HasPrefix(got, `"t.ip";`+wantRemaining+";t=") {
			t.Errorf("RateLimit = %q; want sisa %s", got, wantRemaining)
		}
	}
	w := h.send(t, rlReq{path: "/ip"})
	if w.Code != http.StatusTooManyRequests || errorCode(t, w) != response.CodeRateLimited {
		t.Fatalf("request 3: %d %s; want 429 RATE_LIMITED", w.Code, w.Body)
	}
	if got := w.Header().Get("Retry-After"); got != "1800" { // interval 2/jam = 30 menit
		t.Errorf("Retry-After = %q; want 1800", got)
	}
	if !strings.Contains(w.Body.String(), "1800 detik") {
		t.Errorf("pesan tidak menyebut waktu tunggu: %s", w.Body)
	}
	if n := h.calls.Load(); n != 2 {
		t.Errorf("handler dipanggil %d kali; want 2 (request ditolak tidak sampai handler)", n)
	}
}

func TestRateLimit_ByClientIP(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	exhaust := func(remote string) {
		for range 2 {
			h.send(t, rlReq{path: "/ip", remote: remote})
		}
	}
	exhaust("203.0.113.7:1111")
	if w := h.send(t, rlReq{path: "/ip", remote: "203.0.113.7:2222"}); w.Code != http.StatusTooManyRequests {
		t.Errorf("IP sama port beda: %d; want 429", w.Code)
	}
	if w := h.send(t, rlReq{path: "/ip", remote: "203.0.113.8:1111"}); w.Code != http.StatusOK {
		t.Errorf("IP lain: %d; want 200", w.Code)
	}

	exhaust("[2001:db8:1:2:aaaa::1]:1111")
	if w := h.send(t, rlReq{path: "/ip", remote: "[2001:db8:1:2:ffff::9]:1111"}); w.Code != http.StatusTooManyRequests {
		t.Errorf("IPv6 /64 sama: %d; want 429 (satu pelanggan memegang seluruh /64)", w.Code)
	}
	if w := h.send(t, rlReq{path: "/ip", remote: "[2001:db8:1:3::1]:1111"}); w.Code != http.StatusOK {
		t.Errorf("IPv6 /64 lain: %d; want 200", w.Code)
	}
}

func TestClientIPSubject(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":            "203.0.113.7",
		"::ffff:203.0.113.7":     "203.0.113.7", // IPv4-mapped = IPv4 yang sama
		"2001:db8:1:2:aaaa::1":   "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:1::9": "2001:db8:1:2::/64",
		"bukan-ip":               "bukan-ip",
	} {
		if got := clientIPSubject(in); got != want {
			t.Errorf("clientIPSubject(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestRateLimit_ByUser(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	a, b := uuid.NewString(), uuid.NewString()
	for range 2 {
		h.send(t, rlReq{path: "/user", user: a, remote: "203.0.113.1:1"})
	}
	// IP berbeda tidak membantu: kuncinya user.
	if w := h.send(t, rlReq{path: "/user", user: a, remote: "203.0.113.2:1"}); w.Code != http.StatusTooManyRequests {
		t.Errorf("user sama IP beda: %d; want 429", w.Code)
	}
	if w := h.send(t, rlReq{path: "/user", user: b, remote: "203.0.113.1:1"}); w.Code != http.StatusOK {
		t.Errorf("user lain: %d; want 200", w.Code)
	}
	// Dipasang tanpa Auth → fail closed.
	if w := h.send(t, rlReq{path: "/user"}); w.Code != http.StatusInternalServerError {
		t.Errorf("tanpa principal: %d; want 500", w.Code)
	}
}

func TestRateLimit_LoginEmailCountsOnlyFailures(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	login := func(email, query string) int {
		return h.send(t, rlReq{path: "/login", body: `{"email":"` + email + `","password":"x"}`, query: query}).Code
	}

	for i := range 5 {
		if code := login("budi@mail.com", ""); code != http.StatusOK {
			t.Fatalf("login sukses ke-%d: %d; sukses tidak boleh menghabiskan jatah", i+1, code)
		}
	}
	// Sisa jatah belum pasti saat header dikirim (bisa dikembalikan) → hanya policy yang tampil.
	if w := h.send(t, rlReq{path: "/login", body: `{"email":"budi@mail.com"}`}); w.Header().Get(HeaderRateLimit) != "" ||
		w.Header().Get(HeaderRateLimitPolicy) == "" {
		t.Errorf("header CountOnly: RateLimit=%q Policy=%q; want hanya Policy",
			w.Header().Get(HeaderRateLimit), w.Header().Get(HeaderRateLimitPolicy))
	}
	<-h.emails
	if got := <-h.emails; got != "budi@mail.com" {
		t.Fatalf("handler membaca email %q; body harus utuh setelah middleware", got)
	}

	// Dua kegagalan dengan variasi kapitalisasi/spasi = email yang sama.
	login("budi@mail.com", "?code=401")
	login("  BUDI@Mail.com", "?code=401")
	if w := h.send(t, rlReq{path: "/login", body: `{"email":"budi@mail.com"}`}); w.Code != http.StatusTooManyRequests ||
		!strings.HasPrefix(w.Header().Get(HeaderRateLimit), `"t.email";r=0;`) || w.Header().Get("Retry-After") == "" {
		t.Errorf("setelah 2 gagal: %d RateLimit=%q; want 429 + header sisa (walau password kali ini benar)",
			w.Code, w.Header().Get(HeaderRateLimit))
	}
	if code := login("ani@mail.com", "?code=401"); code != http.StatusUnauthorized {
		t.Errorf("email lain: %d; want 401 (jatah terpisah)", code)
	}
	// Tanpa email: rule dilewati, handler yang menolak.
	if w := h.send(t, rlReq{path: "/login", body: `{"password":"x"}`}); w.Header().Get(HeaderRateLimit) != "" || w.Code != http.StatusOK {
		t.Errorf("tanpa email: %d header=%q; want rule dilewati", w.Code, w.Header().Get(HeaderRateLimit))
	}
}

// Jatah dihabiskan di muka (bukan dicek lalu dicatat setelah gagal): 20 tebakan serentak ke satu
// email tidak bisa semuanya lolos sebelum kegagalan pertama tercatat.
func TestRateLimit_LoginEmailConcurrentGuessesBounded(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 20 {
		wg.Go(func() {
			<-start
			h.send(t, rlReq{path: "/login", body: `{"email":"korban@mail.com"}`, query: "?code=401&slow=1"})
		})
	}
	close(start)
	wg.Wait()
	if n := h.calls.Load(); n != 2 {
		t.Fatalf("handler (Argon2) dijalankan %d kali; want 2", n)
	}
}

func TestRateLimit_BodyTooLarge(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil)})
	big := `{"email":"` + strings.Repeat("a", loginBodyLimit) + `"}`
	if w := h.send(t, rlReq{path: "/login", body: big}); w.Code != http.StatusBadRequest || h.calls.Load() != 0 {
		t.Fatalf("body > 64 KiB: %d calls=%d; want 400 tanpa handler", w.Code, h.calls.Load())
	}
}

// flakyStore: gagal selama fail=true; menghitung panggilan.
type flakyStore struct {
	fail  atomic.Bool
	calls atomic.Int32
	inner *memory.RateLimiter
}

func (s *flakyStore) Allow(ctx context.Context, key string, l domain.RateLimit) (domain.RateLimitDecision, error) {
	s.calls.Add(1)
	if s.fail.Load() {
		return domain.RateLimitDecision{}, errors.New("redis: connection refused")
	}
	return s.inner.Allow(ctx, key, l)
}

func (s *flakyStore) Refund(ctx context.Context, key string, l domain.RateLimit) error {
	if s.fail.Load() {
		return errors.New("redis: connection refused")
	}
	return s.inner.Refund(ctx, key, l)
}

// hangingRL: Redis yang menggantung — baru kembali saat ctx selesai.
type hangingRL struct{ calls atomic.Int32 }

func (s *hangingRL) Allow(ctx context.Context, _ string, _ domain.RateLimit) (domain.RateLimitDecision, error) {
	s.calls.Add(1)
	<-ctx.Done()
	return domain.RateLimitDecision{}, ctx.Err()
}
func (s *hangingRL) Refund(ctx context.Context, _ string, _ domain.RateLimit) error { return nil }

func TestRateLimit_StoreDownFallsBackToLocalLimit(t *testing.T) {
	store := &flakyStore{inner: memory.NewRateLimiter(nil)}
	store.fail.Store(true)
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: store, BreakerCooldown: 200 * time.Millisecond})
	if h.rl.Degraded() {
		t.Fatal("Degraded sebelum gangguan")
	}

	codes := []int{}
	for range 3 {
		codes = append(codes, h.send(t, rlReq{path: "/ip"}).Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 {
		t.Fatalf("status %v; want [200 200 429] — Redis mati tetap dibatasi limiter lokal", codes)
	}
	if n := store.calls.Load(); n != 1 {
		t.Errorf("store dipanggil %d kali; want 1 (breaker: request berikutnya langsung ke lokal)", n)
	}
	if n := h.logs.FilterLevelExact(zapcore.ErrorLevel).Len(); n != 1 {
		t.Errorf("log ERROR %d; want tepat 1 per gangguan", n)
	}
	if !h.rl.Degraded() {
		t.Error("Degraded = false saat Redis mati (gauge metrik)")
	}

	// Refund login sukses diarahkan ke limiter yang menghabiskan jatahnya (lokal).
	for i := range 4 {
		if w := h.send(t, rlReq{path: "/login", body: `{"email":"budi@mail.com"}`}); w.Code != http.StatusOK {
			t.Fatalf("login sukses ke-%d saat Redis mati: %d", i+1, w.Code)
		}
	}

	// Redis pulih: setelah cooldown store dipakai lagi + log INFO.
	store.fail.Store(false)
	time.Sleep(250 * time.Millisecond)
	before := store.calls.Load()
	h.send(t, rlReq{path: "/ip", remote: "198.51.100.1:1"})
	if store.calls.Load() != before+1 {
		t.Error("setelah cooldown store tidak dicoba lagi")
	}
	if h.logs.FilterMessageSnippet("pulih").Len() != 1 {
		t.Error("pemulihan store tidak dicatat")
	}
	if h.rl.Degraded() {
		t.Error("Degraded tetap true setelah store pulih")
	}
	// Probe sukses menutup breaker: semua request berikutnya kembali ke store.
	for range 3 {
		h.send(t, rlReq{path: "/ip", remote: "198.51.100.2:1"})
	}
	if got := store.calls.Load(); got != before+4 {
		t.Errorf("store dipanggil %d kali setelah pulih; want %d (breaker tertutup)", got-before, 4)
	}
}

func TestRateLimit_HangingStoreBoundedByTimeout(t *testing.T) {
	store := &hangingRL{}
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: store, StoreTimeout: 50 * time.Millisecond})
	start := time.Now()
	w := h.send(t, rlReq{path: "/ip"})
	if elapsed := time.Since(start); w.Code != http.StatusOK || elapsed > time.Second {
		t.Fatalf("status %d dalam %v; want 200 lewat limiter lokal ≈50ms", w.Code, elapsed)
	}
	start = time.Now()
	h.send(t, rlReq{path: "/ip"})
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond || store.calls.Load() != 1 {
		t.Errorf("request kedua %v, store dipanggil %d; want langsung lokal (breaker)", elapsed, store.calls.Load())
	}
}

// Half-open: setelah cooldown hanya SATU request yang mencoba store; tanpa ini setiap request
// serentak membayar StoreTimeout saat Redis masih menggantung.
func TestRateLimit_BreakerHalfOpenSingleProbe(t *testing.T) {
	store := &hangingRL{}
	h := newRLHarness(t, RateLimitConfig{
		Enabled: true, Store: store, StoreTimeout: 200 * time.Millisecond, BreakerCooldown: 50 * time.Millisecond,
	})
	h.send(t, rlReq{path: "/ip"}) // membuka breaker
	time.Sleep(80 * time.Millisecond)

	const n = 20
	var wg sync.WaitGroup
	var fast atomic.Int32
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			begin := time.Now()
			w := h.send(t, rlReq{path: "/ip", remote: "198.51.100." + strconv.Itoa(i+1) + ":1"})
			if w.Code == http.StatusOK && time.Since(begin) < 100*time.Millisecond {
				fast.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := store.calls.Load(); got != 2 {
		t.Errorf("store dipanggil %d kali; want 2 (gangguan awal + tepat satu probe)", got)
	}
	if got := fast.Load(); got != n-1 {
		t.Errorf("%d dari %d request langsung lokal; want %d (hanya probe yang menunggu Redis)", got, n, n-1)
	}
	// Probe gagal → breaker terbuka lagi: request berikutnya langsung lokal, ERROR tetap satu.
	h.send(t, rlReq{path: "/ip", remote: "203.0.113.1:1"})
	if got := store.calls.Load(); got != 2 {
		t.Errorf("setelah probe gagal store dipanggil lagi (%d)", got)
	}
	if got := h.logs.FilterLevelExact(zapcore.ErrorLevel).Len(); got != 1 {
		t.Errorf("log ERROR %d; want 1 per gangguan", got)
	}
}

// Probe yang batal karena client pergi tidak membuka breaker lagi: request berikutnya langsung
// boleh menjadi probe.
func TestRateLimit_BreakerProbeCanceledReleasesClaim(t *testing.T) {
	store := &flakyStore{inner: memory.NewRateLimiter(nil)}
	store.fail.Store(true)
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: store, BreakerCooldown: 30 * time.Millisecond})
	h.send(t, rlReq{path: "/ip"})
	time.Sleep(50 * time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.send(t, rlReq{path: "/ip", ctx: ctx})
	before := store.calls.Load()
	store.fail.Store(false)
	h.send(t, rlReq{path: "/ip", remote: "203.0.113.2:1"})
	if store.calls.Load() != before+1 {
		t.Error("probe batal menahan breaker terbuka satu cooldown lagi")
	}
}

func TestRateLimit_ClientGoneIs499(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: true, Store: &hangingRL{}, StoreTimeout: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	w := h.send(t, rlReq{path: "/ip", ctx: ctx})
	if w.Code != response.StatusClientClosedRequest || h.calls.Load() != 0 {
		t.Fatalf("status %d calls=%d; want 499 tanpa handler", w.Code, h.calls.Load())
	}
	if n := h.logs.FilterLevelExact(zapcore.ErrorLevel).Len(); n != 0 {
		t.Errorf("client pergi tercatat sebagai gangguan store (%d ERROR)", n)
	}
}

func TestRateLimit_Disabled(t *testing.T) {
	h := newRLHarness(t, RateLimitConfig{Enabled: false})
	for range 5 {
		if w := h.send(t, rlReq{path: "/ip"}); w.Code != http.StatusOK || w.Header().Get(HeaderRateLimit) != "" {
			t.Fatalf("limiter mati: %d header=%q", w.Code, w.Header().Get(HeaderRateLimit))
		}
	}
}

func TestRateLimit_InvalidRulePanics(t *testing.T) {
	on := NewRateLimiter(RateLimitConfig{Enabled: true, Store: memory.NewRateLimiter(nil), Fallback: memory.NewRateLimiter(nil), StoreTimeout: time.Second})
	off := NewRateLimiter(RateLimitConfig{})
	for name, f := range map[string]func(){
		"tanpa nama":           func() { on.Limit(RateLimitRule{Limit: twoPerHour, By: ByClientIP}) },
		"tanpa subjek":         func() { on.Limit(RateLimitRule{Name: "x", Limit: twoPerHour}) },
		"limit nol saat aktif": func() { on.Limit(RateLimitRule{Name: "x", By: ByClientIP}) },
		"tanpa nama saat mati": func() { off.Limit(RateLimitRule{By: ByClientIP}) },
		"aktif tanpa store":    func() { NewRateLimiter(RateLimitConfig{Enabled: true}) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("want panic")
				}
			}()
			f()
		})
	}
}
