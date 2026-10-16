package domain

import (
	"testing"
	"time"
)

func TestRateLimit_GCRA(t *testing.T) {
	l := RateLimit{Limit: 3, Period: 3 * time.Second} // jatah pulih 1 per detik
	now := time.Unix(1_000, 0)
	var tat time.Time

	// Burst penuh langsung boleh, sisa turun 2,1,0.
	for i, wantRemaining := range []int{2, 1, 0} {
		var d RateLimitDecision
		tat, d = l.Allow(tat, now)
		if !d.Allowed || d.Remaining != wantRemaining || d.RetryAfter != 0 {
			t.Fatalf("request %d: %+v; want allowed remaining=%d", i+1, d, wantRemaining)
		}
	}
	if want := now.Add(3 * time.Second); !tat.Equal(want) {
		t.Fatalf("tat = %v; want %v", tat, want)
	}

	// Ke-4 ditolak, TAT tidak bergeser, retry = satu interval.
	tat2, d := l.Allow(tat, now)
	if d.Allowed || !tat2.Equal(tat) || d.RetryAfter != time.Second || d.ResetAfter != 3*time.Second {
		t.Fatalf("request 4: %+v tat=%v; want ditolak retry 1s reset 3s, tat tetap", d, tat2)
	}

	// Setelah 1 detik tepat satu jatah pulih (bukan direset penuh seperti fixed window).
	later := now.Add(time.Second)
	tat, d = l.Allow(tat, later)
	if !d.Allowed || d.Remaining != 0 {
		t.Fatalf("setelah 1s: %+v; want allowed remaining=0", d)
	}
	if _, d = l.Allow(tat, later); d.Allowed {
		t.Fatal("jatah kedua setelah 1s seharusnya belum pulih")
	}

	// TAT lampau = jatah penuh.
	if _, d = l.Allow(tat, later.Add(time.Hour)); !d.Allowed || d.Remaining != 2 {
		t.Fatalf("setelah lama: %+v; want remaining=2", d)
	}
}

func TestRateLimit_Refund(t *testing.T) {
	l := RateLimit{Limit: 2, Period: 2 * time.Second}
	now := time.Unix(1_000, 0)
	tat, _ := l.Allow(time.Time{}, now)
	tat, _ = l.Allow(tat, now)
	if _, d := l.Allow(tat, now); d.Allowed {
		t.Fatal("jatah seharusnya habis")
	}
	tat = l.Refund(tat, now)
	if _, d := l.Allow(tat, now); !d.Allowed {
		t.Fatal("setelah refund satu jatah seharusnya tersedia")
	}
	// Refund tidak pernah melebihi jatah penuh.
	if got := l.Refund(now, now); !got.Equal(now) {
		t.Fatalf("refund saat penuh = %v; want now", got)
	}
}

func TestRateLimit_Valid(t *testing.T) {
	for _, l := range []RateLimit{{0, time.Second}, {1, 0}, {-1, time.Second}, {10, 5 * time.Nanosecond}} {
		if l.Valid() {
			t.Errorf("%+v Valid() = true", l)
		}
	}
	if !(RateLimit{Limit: 10, Period: time.Minute}).Valid() {
		t.Error("10/menit seharusnya valid")
	}
}
