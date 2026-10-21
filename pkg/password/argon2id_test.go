package password

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Parameter ringan khusus test agar suite tetap cepat; format & logika identik.
var (
	fastParams = Params{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}
	fast       = NewHasher(fastParams, 0)
	ctx        = context.Background()
)

func mustHash(t *testing.T, h *Hasher, pw string) string {
	t.Helper()
	enc, err := h.Hash(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestHashVerifyRoundTrip(t *testing.T) {
	h := mustHash(t, fast, "Rahasia123")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("format PHC tidak sesuai: %s", h)
	}
	if ok, err := fast.Verify(ctx, "Rahasia123", h); err != nil || !ok {
		t.Fatalf("password benar ditolak: ok=%v err=%v", ok, err)
	}
	if ok, err := fast.Verify(ctx, "rahasia123", h); err != nil || ok {
		t.Fatalf("password salah diterima: ok=%v err=%v", ok, err)
	}
}

func TestHashUsesRandomSalt(t *testing.T) {
	a, b := mustHash(t, fast, "sama"), mustHash(t, fast, "sama")
	if a == b {
		t.Fatal("dua hash password yang sama harus berbeda (salt acak)")
	}
}

// Verify wajib memakai parameter dari hash, bukan dari Hasher — supaya hash lama
// tetap valid saat DefaultParams dinaikkan.
func TestVerifyUsesParamsFromHash(t *testing.T) {
	h := mustHash(t, fast, "pw")
	other := NewHasher(DefaultParams, 1)
	if ok, err := other.Verify(ctx, "pw", h); err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestDefaultParams(t *testing.T) {
	if h := mustHash(t, NewHasher(DefaultParams, 1), "pw"); !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("h=%s", h)
	}
}

func TestVerifyMalformed(t *testing.T) {
	valid := mustHash(t, fast, "pw")
	parts := strings.Split(valid, "$")
	salt, key := parts[4], parts[5]

	cases := map[string]string{
		"kosong":          "",
		"bcrypt":          "$2a$10$abcdefghijklmnopqrstuv",
		"argon2i":         "$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key,
		"versi lain":      "$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key,
		"param rusak":     "$argon2id$v=19$m=x,t=1,p=1$" + salt + "$" + key,
		"memory nol":      "$argon2id$v=19$m=0,t=1,p=1$" + salt + "$" + key,
		"memory raksasa":  "$argon2id$v=19$m=99999999,t=1,p=1$" + salt + "$" + key,
		"iterasi raksasa": "$argon2id$v=19$m=64,t=1000,p=1$" + salt + "$" + key,
		"salt bukan b64":  "$argon2id$v=19$m=64,t=1,p=1$!!!$" + key,
		"hash kosong":     "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$",
		"bagian kurang":   "$argon2id$v=19$m=64,t=1,p=1$" + salt,
	}
	for name, enc := range cases {
		t.Run(name, func(t *testing.T) {
			if ok, err := fast.Verify(ctx, "pw", enc); !errors.Is(err, ErrMalformedHash) || ok {
				t.Fatalf("ok=%v err=%v; want ErrMalformedHash", ok, err)
			}
		})
	}
}

// Kapasitas 1, slot sedang dipakai: panggilan dengan ctx yang sudah dibatalkan
// harus langsung gagal dengan ctx.Err(), bukan ikut mengantre.
func TestSemaphore_CanceledContextWhileFull(t *testing.T) {
	h := NewHasher(fastParams, 1)
	h.sem <- struct{}{} // slot satu-satunya terisi
	defer h.release()

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.Hash(canceled, "pw"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Hash err = %v; want context.Canceled", err)
	}
	enc := "$argon2id$v=19$m=64,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2U"
	if _, err := h.Verify(canceled, "pw", enc); !errors.Is(err, context.Canceled) {
		t.Fatalf("Verify err = %v; want context.Canceled", err)
	}
}

func TestSemaphore_DeadlineWhileQueued(t *testing.T) {
	h := NewHasher(fastParams, 1)
	h.sem <- struct{}{}
	defer h.release()

	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(short, "pw"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want DeadlineExceeded", err)
	}
}

// Ctx yang sudah selesai harus menang walau slot kosong (select Go memilih acak).
func TestSemaphore_CanceledContextWithFreeSlot(t *testing.T) {
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for range 50 {
		if _, err := NewHasher(fastParams, 1).Hash(canceled, "pw"); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	}
}

// 40 goroutine (campuran Hash & Verify) tidak pernah melebihi kapasitas 3 secara bersamaan,
// dan kapasitasnya benar-benar terpakai penuh (bukan serial).
func TestSemaphore_NeverExceedsCapacity(t *testing.T) {
	const capacity, workers = 3, 40
	h := NewHasher(fastParams, capacity)
	enc := mustHash(t, h, "pw")

	var active, peak atomic.Int32
	real := h.idKey
	h.idKey = func(pw, salt []byte, ti, mem uint32, th uint8, kl uint32) []byte {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond) // tahan slot agar tumpang-tindih benar terjadi
		active.Add(-1)
		return real(pw, salt, ti, mem, th, kl)
	}

	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = h.Hash(ctx, "pw")
			} else {
				_, err = h.Verify(ctx, "pw", enc)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if got := peak.Load(); got != capacity {
		t.Fatalf("puncak hashing bersamaan = %d; want tepat %d", got, capacity)
	}
	if len(h.sem) != 0 {
		t.Fatalf("slot bocor: %d masih terisi", len(h.sem))
	}
}

// Observer menerima lama antre slot — termasuk antrean yang berakhir karena deadline — dan
// InUse/Capacity melaporkan semaphore yang sama.
func TestWaitObserver_ReportsQueueTime(t *testing.T) {
	var (
		mu    sync.Mutex
		waits []time.Duration
	)
	h := NewHasher(fastParams, 1, WithWaitObserver(func(d time.Duration) {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
	}))
	if h.InUse() != 0 || h.Capacity() != 1 {
		t.Fatalf("awal: in use %d, capacity %d", h.InUse(), h.Capacity())
	}
	h.sem <- struct{}{} // slot penuh
	if h.InUse() != 1 {
		t.Fatalf("in use = %d; want 1", h.InUse())
	}
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(short, "pw"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	h.release()
	_ = mustHash(t, h, "pw")

	mu.Lock()
	defer mu.Unlock()
	if len(waits) != 2 || waits[0] < 30*time.Millisecond || waits[1] >= 30*time.Millisecond {
		t.Fatalf("waits = %v; want [≥30ms (antre sampai deadline), <30ms (slot kosong)]", waits)
	}
	if h.InUse() != 0 {
		t.Fatalf("slot bocor: %d", h.InUse())
	}
}

func TestNewHasher_DefaultCapacity(t *testing.T) {
	if got, want := cap(NewHasher(fastParams, 0).sem), runtime.GOMAXPROCS(0); got != want {
		t.Fatalf("kapasitas default = %d; want GOMAXPROCS %d", got, want)
	}
}

// Known-answer: hash dibuat dengan golang.org/x/crypto v0.48.0 (sebelum naik ke v0.54.0 karena
// dependency testcontainers, T1.18). Hash yang sudah tersimpan di DB wajib tetap terverifikasi
// setelah upgrade library — bila gagal, upgrade itu mengunci semua user keluar.
func TestVerify_KnownAnswerFromOlderXCrypto(t *testing.T) {
	for _, enc := range []string{
		"$argon2id$v=19$m=19456,t=2,p=1$7I2Q50i95QcLgxAJhoMF/Q$mUmEkOQ7ZEfsSGetWXidR/F8gLLzGDMGOS3QNL484Sk", // DefaultParams
		"$argon2id$v=19$m=64,t=1,p=1$B9mcpJG85wnvpxq3snVVKw$KWTlHoNI7TnxC1Rc6DroCFYyRMlOkPtN7ueWsPls9t4",
	} {
		if ok, err := fast.Verify(ctx, "Rahasia123!", enc); err != nil || !ok {
			t.Errorf("hash lama ditolak: ok=%v err=%v (%s)", ok, err, enc)
		}
		if ok, err := fast.Verify(ctx, "Rahasia123", enc); err != nil || ok {
			t.Errorf("password salah diterima: ok=%v err=%v (%s)", ok, err, enc)
		}
	}
}
