package repotest

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RunIdempotencyStoreContract menguji kontrak domain.IdempotencyStore — dijalankan ke
// memory.IdempotencyStore (unit) dan Redis asli (integration), sehingga keduanya setara.
// newStore dipanggil sekali per subtest.
func RunIdempotencyStoreContract(t *testing.T, newStore func(t *testing.T) domain.IdempotencyStore) {
	ctx := context.Background()
	const ttl = time.Minute
	scope := func() domain.IdempotencyScope {
		return domain.IdempotencyScope{UserID: uuid.Must(uuid.NewV7()), Endpoint: "wallet.transfer", Key: uuid.NewString()}
	}
	begin := func(t *testing.T, s domain.IdempotencyStore, sc domain.IdempotencyScope, hash string) (string, *domain.IdempotencyRecord) {
		t.Helper()
		tok, rec, err := s.Begin(ctx, sc, hash, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return tok, rec
	}

	t.Run("Begin pertama mengambil key, berikutnya melihat processing + hash", func(t *testing.T) {
		s, sc := newStore(t), scope()
		tok, rec := begin(t, s, sc, "h1")
		if tok == "" || rec != nil {
			t.Fatalf("Begin pertama: token=%q rec=%+v; want token terisi, rec nil", tok, rec)
		}
		tok2, rec := begin(t, s, sc, "h2")
		if tok2 != "" || rec == nil || rec.Status != domain.IdempotencyProcessing || rec.RequestHash != "h1" {
			t.Fatalf("Begin kedua: token=%q rec=%+v; want rec processing hash h1 (hash lama, tidak ditimpa)", tok2, rec)
		}
	})

	t.Run("Complete menyimpan response biner apa adanya", func(t *testing.T) {
		s, sc := newStore(t), scope()
		tok, _ := begin(t, s, sc, "h")
		body := []byte("{\"data\":\"\x00\xff é\"}\n")
		res := domain.StoredResponse{StatusCode: 201, ContentType: "application/json; charset=utf-8", Body: body}
		if err := s.Complete(ctx, sc, tok, res, ttl); err != nil {
			t.Fatal(err)
		}
		body[0] = 'X' // store tidak boleh berbagi slice dengan pemanggil
		_, rec := begin(t, s, sc, "h")
		if rec == nil || rec.Status != domain.IdempotencyCompleted || rec.RequestHash != "h" ||
			rec.Response.StatusCode != 201 || rec.Response.ContentType != res.ContentType ||
			!bytes.Equal(rec.Response.Body, []byte("{\"data\":\"\x00\xff é\"}\n")) {
			t.Fatalf("record = %+v", rec)
		}
	})

	t.Run("token salah tidak bisa Complete/Release", func(t *testing.T) {
		s, sc := newStore(t), scope()
		begin(t, s, sc, "h")
		if err := s.Complete(ctx, sc, "bukan-pemilik", domain.StoredResponse{StatusCode: 201}, ttl); !errors.Is(err, domain.ErrIdempotencyNotOwner) {
			t.Errorf("Complete token salah: %v; want ErrIdempotencyNotOwner", err)
		}
		if err := s.Release(ctx, sc, "bukan-pemilik"); !errors.Is(err, domain.ErrIdempotencyNotOwner) {
			t.Errorf("Release token salah: %v; want ErrIdempotencyNotOwner", err)
		}
		if _, rec := begin(t, s, sc, "h"); rec == nil || rec.Status != domain.IdempotencyProcessing {
			t.Errorf("record setelah operasi token salah = %+v; want tetap processing", rec)
		}
	})

	t.Run("Release menghapus key: Begin berikutnya mengambil ulang", func(t *testing.T) {
		s, sc := newStore(t), scope()
		tok, _ := begin(t, s, sc, "h")
		if err := s.Release(ctx, sc, tok); err != nil {
			t.Fatal(err)
		}
		if tok2, rec := begin(t, s, sc, "h2"); tok2 == "" || rec != nil || tok2 == tok {
			t.Fatalf("Begin setelah Release: token=%q rec=%+v; want key diambil ulang dengan token baru", tok2, rec)
		}
		if err := s.Release(ctx, sc, tok); !errors.Is(err, domain.ErrIdempotencyNotOwner) {
			t.Errorf("Release ulang dengan token lama: %v; want ErrIdempotencyNotOwner", err)
		}
	})

	// Request lambat melewati ProcessingTTL; key diambil request lain. Request lambat tidak boleh
	// menimpa/menghapus milik request baru.
	t.Run("processing kedaluwarsa: pemilik lama tidak menimpa pemilik baru", func(t *testing.T) {
		s, sc := newStore(t), scope()
		const short = 50 * time.Millisecond
		old, _, err := s.Begin(ctx, sc, "h", short)
		if err != nil {
			t.Fatal(err)
		}
		var fresh string
		waitFor(t, 3*time.Second, func() bool {
			fresh, _, err = s.Begin(ctx, sc, "h", ttl)
			return err != nil || fresh != ""
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Complete(ctx, sc, old, domain.StoredResponse{StatusCode: 201}, ttl); !errors.Is(err, domain.ErrIdempotencyNotOwner) {
			t.Errorf("Complete pemilik lama: %v; want ErrIdempotencyNotOwner", err)
		}
		if err := s.Release(ctx, sc, old); !errors.Is(err, domain.ErrIdempotencyNotOwner) {
			t.Errorf("Release pemilik lama: %v; want ErrIdempotencyNotOwner", err)
		}
		if err := s.Complete(ctx, sc, fresh, domain.StoredResponse{StatusCode: 201}, ttl); err != nil {
			t.Errorf("Complete pemilik baru: %v", err)
		}
	})

	t.Run("completed kedaluwarsa setelah TTL", func(t *testing.T) {
		s, sc := newStore(t), scope()
		tok, _ := begin(t, s, sc, "h")
		if err := s.Complete(ctx, sc, tok, domain.StoredResponse{StatusCode: 201}, 50*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		waitFor(t, 3*time.Second, func() bool {
			tok, _, err := s.Begin(ctx, sc, "h", ttl)
			return err != nil || tok != ""
		})
	})

	// Key milik user lain / endpoint lain = key berbeda (tanpa user_id, user B membaca response A).
	t.Run("scope berbeda tidak saling melihat", func(t *testing.T) {
		s, sc := newStore(t), scope()
		begin(t, s, sc, "h")
		for name, other := range map[string]domain.IdempotencyScope{
			"user lain":     {UserID: uuid.Must(uuid.NewV7()), Endpoint: sc.Endpoint, Key: sc.Key},
			"endpoint lain": {UserID: sc.UserID, Endpoint: "wallet.topup_simulated", Key: sc.Key},
		} {
			if tok, rec := begin(t, s, other, "h"); tok == "" || rec != nil {
				t.Errorf("%s: token=%q rec=%+v; want key terpisah", name, tok, rec)
			}
		}
	})

	t.Run("50 Begin serentak, key sama → tepat satu pemilik", func(t *testing.T) {
		s, sc := newStore(t), scope()
		const n = 50
		tokens := make([]string, n)
		errs := make([]error, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				<-start
				tokens[i], _, errs[i] = s.Begin(ctx, sc, "h", ttl)
			})
		}
		close(start)
		wg.Wait()
		owners := 0
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("Begin #%d: %v", i, errs[i])
			}
			if tokens[i] != "" {
				owners++
			}
		}
		if owners != 1 {
			t.Fatalf("pemilik = %d; want 1", owners)
		}
	})
}

// waitFor mem-polling cond sampai true atau deadline (untuk TTL — tidak ada sinyal selain waktu).
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		select {
		case <-ctx.Done():
			t.Fatal("kondisi tidak tercapai sebelum batas waktu")
		case <-tick.C:
		}
	}
}
