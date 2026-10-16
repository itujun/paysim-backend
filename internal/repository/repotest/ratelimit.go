package repotest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RunRateLimiterContract menguji kontrak domain.RateLimiter — dijalankan ke memory.RateLimiter
// (unit) dan Redis asli (integration), sehingga fallback lokal dan Redis berperilaku sama.
// Memakai jam asli (Redis memakai TIME server), jadi toleransi waktu dibuat longgar.
func RunRateLimiterContract(t *testing.T, newLimiter func(t *testing.T) domain.RateLimiter) {
	ctx := context.Background()
	key := func() string { return "ratelimit:test:" + uuid.NewString() }
	hourly := func(n int) domain.RateLimit { return domain.RateLimit{Limit: n, Period: time.Hour} }
	allow := func(t *testing.T, r domain.RateLimiter, k string, l domain.RateLimit) domain.RateLimitDecision {
		t.Helper()
		d, err := r.Allow(ctx, k, l)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	t.Run("burst sebesar Limit lalu ditolak dengan RetryAfter satu interval", func(t *testing.T) {
		r, k, l := newLimiter(t), key(), hourly(3)
		for i, want := range []int{2, 1, 0} {
			d := allow(t, r, k, l)
			if !d.Allowed || d.Remaining != want || d.RetryAfter != 0 {
				t.Fatalf("request %d: %+v; want allowed remaining=%d", i+1, d, want)
			}
		}
		d := allow(t, r, k, l)
		// interval = 20 menit; beberapa ms sudah berlalu sejak request pertama.
		if d.Allowed || d.RetryAfter <= 19*time.Minute || d.RetryAfter > 20*time.Minute ||
			d.ResetAfter <= 59*time.Minute || d.ResetAfter > time.Hour {
			t.Fatalf("request 4: %+v; want ditolak, retry ≈20m, reset ≈1h", d)
		}
	})

	t.Run("key berbeda tidak berbagi jatah", func(t *testing.T) {
		r, l := newLimiter(t), hourly(1)
		k1, k2 := key(), key()
		allow(t, r, k1, l)
		if d := allow(t, r, k2, l); !d.Allowed {
			t.Fatalf("key lain ikut terbatas: %+v", d)
		}
		if d := allow(t, r, k1, l); d.Allowed {
			t.Fatal("key pertama seharusnya sudah habis")
		}
	})

	t.Run("Refund mengembalikan tepat satu jatah", func(t *testing.T) {
		r, k, l := newLimiter(t), key(), hourly(2)
		allow(t, r, k, l)
		allow(t, r, k, l)
		if err := r.Refund(ctx, k, l); err != nil {
			t.Fatal(err)
		}
		if d := allow(t, r, k, l); !d.Allowed {
			t.Fatalf("setelah refund: %+v; want allowed", d)
		}
		if d := allow(t, r, k, l); d.Allowed {
			t.Fatal("refund memberi lebih dari satu jatah")
		}
	})

	t.Run("Refund tidak pernah melebihi jatah penuh", func(t *testing.T) {
		r, k, l := newLimiter(t), key(), hourly(2)
		for range 3 {
			if err := r.Refund(ctx, k, l); err != nil {
				t.Fatal(err)
			}
		}
		allow(t, r, k, l)
		allow(t, r, k, l)
		if d := allow(t, r, k, l); d.Allowed {
			t.Fatal("refund di key kosong menambah jatah melebihi Limit")
		}
	})

	t.Run("jatah pulih bertahap setelah RetryAfter", func(t *testing.T) {
		r, k := newLimiter(t), key()
		l := domain.RateLimit{Limit: 2, Period: 400 * time.Millisecond}
		allow(t, r, k, l)
		allow(t, r, k, l)
		d := allow(t, r, k, l)
		if d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > 200*time.Millisecond {
			t.Fatalf("request 3: %+v; want ditolak retry ≤200ms", d)
		}
		time.Sleep(d.RetryAfter + 20*time.Millisecond)
		if d := allow(t, r, k, l); !d.Allowed || d.Remaining != 0 {
			t.Fatalf("setelah RetryAfter: %+v; want satu jatah (bukan reset penuh)", d)
		}
	})

	t.Run("50 request serentak, Limit 10 → tepat 10 lolos", func(t *testing.T) {
		r, k, l := newLimiter(t), key(), hourly(10)
		var allowed atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 50 {
			wg.Go(func() {
				<-start
				d, err := r.Allow(ctx, k, l)
				if err != nil {
					t.Error(err)
					return
				}
				if d.Allowed {
					allowed.Add(1)
				}
			})
		}
		close(start)
		wg.Wait()
		if n := allowed.Load(); n != 10 {
			t.Fatalf("lolos %d; want 10", n)
		}
	})

	t.Run("limit tidak valid dan ctx batal → error", func(t *testing.T) {
		r := newLimiter(t)
		if _, err := r.Allow(ctx, key(), domain.RateLimit{}); err == nil {
			t.Error("limit nol: want error")
		}
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := r.Allow(cctx, key(), hourly(1)); err == nil {
			t.Error("ctx batal: want error")
		}
	})
}
