package domain

import (
	"context"
	"time"
)

// RateLimit = paling banyak Limit request per Period, boleh sekaligus (burst = Limit), lalu
// jatah pulih bertahap satu per Period/Limit — bukan direset di batas jendela. Fixed window
// mengizinkan 2×Limit di sekitar batas jendela; GCRA tidak.
type RateLimit struct {
	Limit  int
	Period time.Duration
}

func (l RateLimit) Valid() bool {
	return l.Limit > 0 && l.Period > 0 && l.Period/time.Duration(l.Limit) > 0
}

// Interval: jeda pulihnya satu jatah (emission interval GCRA).
func (l RateLimit) Interval() time.Duration { return l.Period / time.Duration(l.Limit) }

// RateLimitDecision adalah hasil satu pemeriksaan limit.
type RateLimitDecision struct {
	Allowed   bool
	Remaining int // jatah tersisa setelah request ini
	// RetryAfter: kapan request berikutnya boleh (> 0 hanya bila ditolak).
	RetryAfter time.Duration
	// ResetAfter: kapan jatah kembali penuh.
	ResetAfter time.Duration
}

// GCRA (Generic Cell Rate Algorithm) — satu-satunya state per key adalah TAT (theoretical arrival
// time): saat jatah kembali penuh. Implementasi Redis (skrip Lua) memakai rumus yang sama; kesetaraan
// keduanya dikunci repotest.RunRateLimiterContract.
//
// Allow menghitung keputusan untuk satu request pada waktu now. tat nol/lampau = jatah penuh.
// Ditolak → newTAT == tat (request yang ditolak tidak menghabiskan jatah).
func (l RateLimit) Allow(tat, now time.Time) (newTAT time.Time, d RateLimitDecision) {
	if tat.Before(now) {
		tat = now
	}
	interval := l.Interval()
	next := tat.Add(interval)
	if allowAt := next.Add(-l.Period); allowAt.After(now) {
		return tat, RateLimitDecision{RetryAfter: allowAt.Sub(now), ResetAfter: tat.Sub(now)}
	}
	return next, RateLimitDecision{
		Allowed:    true,
		Remaining:  int((l.Period - next.Sub(now)) / interval),
		ResetAfter: next.Sub(now),
	}
}

// Refund mengembalikan satu jatah (mis. login yang ternyata berhasil tidak dihitung). Tidak
// pernah melebihi jatah penuh: hasil ≤ now berarti key boleh dihapus.
func (l RateLimit) Refund(tat, now time.Time) time.Time {
	if t := tat.Add(-l.Interval()); t.After(now) {
		return t
	}
	return now
}

// RateLimiter menyimpan state rate limit per key (implementasi: Redis; memory = fallback lokal
// saat Redis tidak terjangkau dan untuk test). Setiap method atomik per key.
type RateLimiter interface {
	// Allow menghabiskan satu jatah key bila tersedia.
	Allow(ctx context.Context, key string, l RateLimit) (RateLimitDecision, error)
	// Refund mengembalikan satu jatah yang sudah dihabiskan Allow.
	Refund(ctx context.Context, key string, l RateLimit) error
}
