package memory

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RateLimiter: GCRA di memori proses (aturan domain.RateLimit.Allow/Refund). Dua peran:
//   - fallback production saat Redis tidak terjangkau — batas tetap berlaku per proses
//     (PaySim satu binary, jadi praktis setara limiter bersama);
//   - pengganti Redis di test.
//
// Key yang jatahnya sudah penuh kembali (TAT ≤ now) dibuang secara berkala, sehingga memori
// sebanding dengan jumlah key yang aktif dalam satu Period, bukan seluruh IP yang pernah datang.
type RateLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	tat       map[string]time.Time
	sweepSize int // ukuran map yang memicu pembersihan berikutnya
}

const minSweepSize = 1024

var _ domain.RateLimiter = (*RateLimiter)(nil)

// NewRateLimiter: now nil = time.Now.
func NewRateLimiter(now func() time.Time) *RateLimiter {
	if now == nil {
		now = time.Now
	}
	return &RateLimiter{now: now, tat: map[string]time.Time{}, sweepSize: minSweepSize}
}

func (r *RateLimiter) Allow(ctx context.Context, key string, l domain.RateLimit) (domain.RateLimitDecision, error) {
	if err := checkRateLimit(ctx, key, l); err != nil {
		return domain.RateLimitDecision{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	tat, d := l.Allow(r.tat[key], now)
	r.tat[key] = tat
	r.sweep(now)
	return d, nil
}

func (r *RateLimiter) Refund(ctx context.Context, key string, l domain.RateLimit) error {
	if err := checkRateLimit(ctx, key, l); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.tat[key]
	if !ok {
		return nil
	}
	now := r.now()
	if tat := l.Refund(cur, now); tat.After(now) {
		r.tat[key] = tat
	} else {
		delete(r.tat, key) // jatah penuh = sama dengan key tidak ada (setara DEL di Redis)
	}
	return nil
}

func checkRateLimit(ctx context.Context, key string, l domain.RateLimit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !l.Valid() {
		return fmt.Errorf("memory: rate limit %q: limit tidak valid %+v", key, l)
	}
	return nil
}

// sweep: pemanggil memegang mu. Amortized O(1): hanya berjalan saat map dua kali lebih besar
// dari hasil pembersihan terakhir.
func (r *RateLimiter) sweep(now time.Time) {
	if len(r.tat) < r.sweepSize {
		return
	}
	for k, tat := range r.tat {
		if !tat.After(now) {
			delete(r.tat, k)
		}
	}
	r.sweepSize = max(minSweepSize, 2*len(r.tat))
}

// Len (helper test): jumlah key yang tersimpan.
func (r *RateLimiter) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tat)
}
