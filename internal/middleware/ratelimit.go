package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const (
	// Header rate limit (draft IETF httpapi-ratelimit-headers): kebijakan & sisa jatah per rule.
	HeaderRateLimitPolicy = "RateLimit-Policy"
	HeaderRateLimit       = "RateLimit"

	defaultBreakerCooldown = 5 * time.Second
	refundTimeout          = time.Second
	// loginBodyLimit = batas bindJSON di handler (body dibaca di sini untuk mengambil email).
	loginBodyLimit = 64 << 10
)

// RateLimitSubject: siapa yang dibatasi oleh sebuah rule.
type RateLimitSubject int

const (
	// ByClientIP: IP klien dari c.ClientIP() (X-Forwarded-For hanya dari TRUSTED_PROXIES).
	// IPv6 dikelompokkan per /64 — satu pelanggan biasanya memegang seluruh /64.
	ByClientIP RateLimitSubject = iota + 1
	// ByUser: Principal dari Auth — wajib dipasang SETELAH Auth.
	ByUser
	// ByLoginEmail: field "email" body JSON (ternormalisasi, di-hash SHA-256 agar email tidak
	// tersimpan di Redis). Body tanpa email → rule dilewati (handler menolaknya tanpa Argon2).
	ByLoginEmail
)

// RateLimitRule: satu batas pada satu route.
type RateLimitRule struct {
	// Name: bagian key Redis (ratelimit:{name}:{subjek}) & header RateLimit-Policy. Route yang
	// memakai Name sama berbagi jatah (mis. register user & merchant).
	Name  string
	Limit domain.RateLimit
	By    RateLimitSubject
	// CountOnly: nil = setiap request menghabiskan jatah. Terisi = jatah dihabiskan di muka
	// (atomik: request serentak tidak bisa melewati batas), lalu dikembalikan bila
	// CountOnly(status response) false — mis. login per email hanya menghitung 401.
	CountOnly func(status int) bool
}

// RateLimitConfig: Store = Redis, Fallback = limiter lokal (memory) saat Redis gagal/lambat.
type RateLimitConfig struct {
	Enabled      bool
	Store        domain.RateLimiter
	Fallback     domain.RateLimiter
	StoreTimeout time.Duration
	// BreakerCooldown: setelah store gagal, request berikutnya langsung memakai Fallback selama
	// ini — Redis yang menggantung tidak menambah StoreTimeout ke SETIAP login/transfer selama
	// gangguan. 0 = 5 detik.
	BreakerCooldown time.Duration
	Logger          *zap.Logger
}

// RateLimiter merakit middleware per rule dengan store + circuit breaker bersama.
type RateLimiter struct {
	cfg RateLimitConfig
	// breakerUntil (unix nano): 0 = tertutup (store dipakai). Terisi = terbuka sampai waktu ini;
	// setelahnya half-open: tepat SATU request (pemenang CAS) menjadi probe ke store, sisanya tetap
	// lokal sampai probe berhasil (→ 0) atau gagal (→ terbuka lagi). degraded: sudah dicatat ERROR
	// untuk gangguan yang sedang berlangsung (satu log per gangguan, bukan per request).
	breakerUntil atomic.Int64
	degraded     atomic.Bool
}

// NewRateLimiter: Enabled=false → semua rule menjadi pass-through (RATE_LIMIT_ENABLED=false).
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	if cfg.Enabled && (cfg.Store == nil || cfg.Fallback == nil || cfg.StoreTimeout <= 0) {
		panic("middleware.NewRateLimiter: Store, Fallback, dan StoreTimeout wajib diisi")
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	if cfg.BreakerCooldown <= 0 {
		cfg.BreakerCooldown = defaultBreakerCooldown
	}
	return &RateLimiter{cfg: cfg}
}

// Limit: middleware untuk satu rule. Rule tidak valid → panic saat startup (sama dengan
// RequireRole tanpa role). Saat limiter mati hanya Name/By yang diperiksa (angka limit boleh
// kosong di router test; nilai production sudah divalidasi config).
//
//   - jatah habis → 429 RATE_LIMITED + Retry-After (detik)
//   - store gagal → limiter lokal (fail open terbatas), ERROR dicatat sekali per gangguan
//
// Dipasang SEBELUM Idempotency: request yang ditolak tidak boleh mengambil Idempotency-Key.
func (rl *RateLimiter) Limit(rule RateLimitRule) gin.HandlerFunc {
	if rule.Name == "" || rule.By < ByClientIP || rule.By > ByLoginEmail || (rl.cfg.Enabled && !rule.Limit.Valid()) {
		panic(fmt.Sprintf("middleware.RateLimiter.Limit: rule tidak valid %+v", rule))
	}
	if !rl.cfg.Enabled {
		return func(c *gin.Context) { c.Next() }
	}
	policy := fmt.Sprintf("%q;q=%d;w=%d", rule.Name, rule.Limit.Limit, ceilSeconds(rule.Limit.Period))

	return func(c *gin.Context) {
		subject, ok := rateLimitSubject(c, rule.By)
		if !ok {
			return // response sudah ditulis (500 wiring) atau rule dilewati lewat c.Next
		}
		key := "ratelimit:" + rule.Name + ":" + subject

		d, used, err := rl.allow(c, key, rule.Limit)
		if err != nil {
			if !response.ContextError(c, err) {
				_ = c.Error(err)
				response.InternalError(c)
			}
			return
		}
		h := c.Writer.Header()
		h.Add(HeaderRateLimitPolicy, policy)
		// CountOnly: sisa jatah baru pasti setelah handler (bisa dikembalikan), sedangkan header
		// terkirim sebelumnya — angka yang menyesatkan lebih buruk daripada tidak ada.
		if rule.CountOnly == nil || !d.Allowed {
			h.Add(HeaderRateLimit, fmt.Sprintf("%q;r=%d;t=%d", rule.Name, d.Remaining, ceilSeconds(d.ResetAfter)))
		}
		if !d.Allowed {
			retry := ceilSeconds(d.RetryAfter)
			c.Header("Retry-After", strconv.FormatInt(retry, 10))
			response.Error(c, http.StatusTooManyRequests, response.CodeRateLimited,
				fmt.Sprintf("Terlalu banyak permintaan, coba lagi dalam %d detik", retry))
			return
		}

		c.Next()

		if rule.CountOnly != nil && !rule.CountOnly(c.Writer.Status()) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), refundTimeout)
			defer cancel()
			if err := used.Refund(ctx, key, rule.Limit); err != nil {
				_ = c.Error(fmt.Errorf("rate limit %s: refund: %w", rule.Name, err))
			}
		}
	}
}

// Degraded: true selama store (Redis) dianggap terganggu dan limit memakai limiter lokal per
// proses — sejak kegagalan pertama sampai satu panggilan store berhasil lagi. Dibaca metrik.
func (rl *RateLimiter) Degraded() bool { return rl.degraded.Load() }

// allow: store dulu (dibatasi StoreTimeout), fallback lokal bila gagal atau breaker terbuka.
// Error hanya dikembalikan bila ctx request sendiri selesai, atau fallback ikut gagal.
func (rl *RateLimiter) allow(c *gin.Context, key string, l domain.RateLimit) (domain.RateLimitDecision, domain.RateLimiter, error) {
	reqCtx := c.Request.Context()
	if probe, claimed, ok := rl.useStore(); ok {
		ctx, cancel := context.WithTimeout(reqCtx, rl.cfg.StoreTimeout)
		d, err := rl.cfg.Store.Allow(ctx, key, l)
		cancel()
		if err == nil {
			rl.breakerUntil.Store(0)
			if rl.degraded.CompareAndSwap(true, false) {
				rl.cfg.Logger.Info("rate limit: store pulih, kembali memakai Redis")
			}
			return d, rl.cfg.Store, nil
		}
		if reqCtx.Err() != nil {
			// Client pergi: bukan bukti store sehat/rusak — probe dilepas agar request lain mencoba.
			rl.breakerUntil.CompareAndSwap(claimed, probe)
			return domain.RateLimitDecision{}, nil, reqCtx.Err()
		}
		rl.breakerUntil.Store(time.Now().Add(rl.cfg.BreakerCooldown).UnixNano())
		if rl.degraded.CompareAndSwap(false, true) {
			rl.cfg.Logger.Error("rate limit: store tidak terjangkau, memakai limiter lokal",
				zap.Error(err), zap.String("request_id", GetRequestID(c)),
				zap.Duration("cooldown", rl.cfg.BreakerCooldown))
		}
	}
	d, err := rl.cfg.Fallback.Allow(reqCtx, key, l)
	if err != nil {
		return domain.RateLimitDecision{}, nil, fmt.Errorf("rate limit: fallback: %w", err)
	}
	return d, rl.cfg.Fallback, nil
}

// useStore: tertutup → semua request ke store. Terbuka & cooldown lewat → hanya pemenang CAS yang
// menjadi probe; breakerUntil diklaim (now + cooldown) selama probe berjalan sehingga request
// lain tetap lokal walau probe menggantung sampai StoreTimeout. prev/claimed dipakai untuk
// melepas klaim bila probe batal karena client pergi.
func (rl *RateLimiter) useStore() (prev, claimed int64, ok bool) {
	until := rl.breakerUntil.Load()
	if until == 0 {
		return 0, 0, true
	}
	now := time.Now()
	if now.UnixNano() < until {
		return 0, 0, false
	}
	claimed = now.Add(rl.cfg.BreakerCooldown).UnixNano()
	return until, claimed, rl.breakerUntil.CompareAndSwap(until, claimed)
}

// rateLimitSubject: ok=false → pemanggil berhenti (response sudah ditulis, atau rule dilewati
// dan chain sudah dilanjutkan di sini).
func rateLimitSubject(c *gin.Context, by RateLimitSubject) (string, bool) {
	switch by {
	case ByClientIP:
		return clientIPSubject(c.ClientIP()), true
	case ByUser:
		p, ok := PrincipalFrom(c)
		if !ok {
			_ = c.Error(errors.New("middleware.RateLimiter: rule ByUser dipasang tanpa Auth"))
			response.InternalError(c)
			return "", false
		}
		return p.UserID.String(), true
	default: // ByLoginEmail
		email, err := loginEmail(c)
		if err != nil {
			response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Body request harus JSON valid (maks 64 KiB)")
			return "", false
		}
		if email == "" {
			c.Next()
			return "", false
		}
		sum := sha256.Sum256([]byte(email))
		return hex.EncodeToString(sum[:]), true
	}
}

// clientIPSubject: IPv4 (termasuk IPv4-mapped IPv6) apa adanya, IPv6 per /64.
func clientIPSubject(raw string) string {
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

// loginEmail membaca body lalu mengembalikannya untuk handler. JSON tidak valid → "" (handler
// yang menolak dengan pesan biasanya); body melebihi batas → error.
func loginEmail(c *gin.Context) (string, error) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, loginBodyLimit))
	if err != nil {
		return "", err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(body, &req) != nil {
		return "", nil
	}
	return domain.NormalizeEmail(req.Email), nil
}

func ceilSeconds(d time.Duration) int64 {
	return int64(math.Ceil(d.Seconds()))
}

// CountOnlyStatus: helper CountOnly — hanya status tertentu yang menghabiskan jatah.
func CountOnlyStatus(status int) func(int) bool {
	return func(s int) bool { return s == status }
}
