package memory_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestRateLimiterContract_Memory(t *testing.T) {
	repotest.RunRateLimiterContract(t, func(*testing.T) domain.RateLimiter {
		return memory.NewRateLimiter(nil)
	})
}

// Fallback production menerima key dari IP mana pun selama Redis mati: key yang jatahnya sudah
// pulih wajib dibuang, bukan menumpuk sampai proses kehabisan memori.
func TestRateLimiter_SweepsRecoveredKeys(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1_000, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	r := memory.NewRateLimiter(clock)
	l := domain.RateLimit{Limit: 5, Period: time.Minute}
	ctx := context.Background()

	for i := range 5000 {
		if _, err := r.Allow(ctx, "ip:"+strconv.Itoa(i), l); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	// Ambang pembersihan berikutnya 2× ukuran sebelumnya (8192): 4000 key baru melewatinya.
	for i := range 4000 {
		if _, err := r.Allow(ctx, "ip-baru:"+strconv.Itoa(i), l); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.Len(); n > 4000 {
		t.Fatalf("Len = %d; key lama yang sudah pulih tidak dibuang", n)
	}
}
