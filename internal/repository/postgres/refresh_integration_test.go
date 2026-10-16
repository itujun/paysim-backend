//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
)

// newSession: user baru + satu refresh token aktif (awal family). Hash cukup string unik —
// hashing token diuji di usecase auth.
func newSession(t *testing.T) (domain.User, string) {
	t.Helper()
	ctx := context.Background()
	u := domain.User{Email: "rt-" + uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleUser}
	if err := postgres.NewUserRepository(pool).CreateWithWallet(ctx, &u); err != nil {
		t.Fatal(err)
	}
	hash := "h-" + uuid.NewString()
	tok := domain.RefreshToken{UserID: u.ID, FamilyID: uuid.Must(uuid.NewV7()), TokenHash: hash, ExpiresAt: time.Now().Add(time.Hour)}
	if err := postgres.NewRefreshTokenRepository(pool).Create(ctx, &tok); err != nil {
		t.Fatal(err)
	}
	return u, hash
}

// holdTokenRow membuka tx yang mengunci baris token sampai release dipanggil, dan mengembalikan
// PID backend-nya. Dipakai untuk MENGANTREKAN tx lain di belakangnya dalam urutan yang dipastikan
// (waitLockWaiters), bukan mengandalkan timing goroutine.
func holdTokenRow(t *testing.T, hash string) (holder int32, release func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = tx.Commit(ctx) })
	t.Cleanup(release)
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM refresh_tokens WHERE token_hash = $1 FOR NO KEY UPDATE`, hash); err != nil {
		t.Fatal(err)
	}
	return holder, release
}

// lockChainQuery menghitung backend yang (transitif) tertahan oleh holder: menunggu holder
// langsung, atau menunggu backend lain yang sedang menunggu holder (mis. logout antre di baris
// users yang dipegang Rotate, sementara Rotate antre di baris token milik holder). Hanya rantai
// milik test ini yang terhitung — waiter lock dari test lain di container yang sama tidak.
const lockChainQuery = `WITH RECURSIVE chain(pid) AS (
	SELECT $1::int
	UNION
	SELECT a.pid FROM pg_stat_activity a JOIN chain c ON c.pid = ANY (pg_blocking_pids(a.pid))
) SELECT count(*) - 1 FROM chain`

// waitLockWaiters menunggu sampai tepat n backend antre di belakang holder. Kondisi diamati
// langsung dari pg_stat_activity/pg_blocking_pids dengan polling ber-deadline — bukan tebakan sleep.
func waitLockWaiters(t *testing.T, holder int32, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	var got int
	for {
		if err := pool.QueryRow(ctx, lockChainQuery, holder).Scan(&got); err != nil && ctx.Err() == nil {
			t.Fatal(err)
		}
		if got == n {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("backend antre di belakang holder (pid %d) = %d; want %d", holder, got, n)
		case <-tick.C:
		}
	}
}

// async menjalankan fn di goroutine; hasilnya dibaca dari channel.
func async(fn func() error) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	return ch
}

func TestRotate_Postgres(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewRefreshTokenRepository(pool)
	now := time.Now

	// Dua refresh dengan token sama sama-sama sudah antre sebelum baris dilepas. Dengan lock
	// (FOR NO KEY UPDATE di query baca), yang kedua membaca token yang SUDAH di-revoke yang
	// pertama → reuse → family dicabut. Tanpa lock, keduanya membaca token belum di-revoke (baca
	// tidak menunggu; hanya UPDATE yang antre) → dua sesi sah dari satu token.
	t.Run("lock token: refresh kedua membaca hasil yang pertama", func(t *testing.T) {
		_, hash := newSession(t)
		holder, release := holdTokenRow(t, hash)
		a := async(func() error { _, err := repo.Rotate(ctx, hash, "a-"+uuid.NewString(), now()); return err })
		waitLockWaiters(t, holder, 1)
		b := async(func() error { _, err := repo.Rotate(ctx, hash, "b-"+uuid.NewString(), now()); return err })
		waitLockWaiters(t, holder, 2)
		release()

		errA, errB := <-a, <-b
		if errA != nil || !errors.Is(errB, domain.ErrRefreshTokenReused) {
			t.Fatalf("rotasi pertama err=%v, kedua err=%v; want nil dan ErrRefreshTokenReused", errA, errB)
		}
	})

	t.Run("20 refresh serentak dengan token sama → tepat 1 sukses", func(t *testing.T) {
		const n = 20
		_, hash := newSession(t)
		errs := make([]error, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				<-start
				_, errs[i] = repo.Rotate(ctx, hash, "c-"+uuid.NewString(), now())
			})
		}
		close(start)
		wg.Wait()
		ok := 0
		for i, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, domain.ErrRefreshTokenReused):
				t.Errorf("rotasi #%d: %v; want nil atau ErrRefreshTokenReused", i, err)
			}
		}
		if ok != 1 {
			t.Fatalf("sukses = %d; want 1", ok)
		}
	})

	// Reuse mengembalikan error, tetapi pencabutan family WAJIB ter-COMMIT (bukan ikut rollback):
	// pengganti hasil rotasi sah pun tidak bisa dipakai lagi.
	t.Run("reuse mencabut family dan pencabutan ter-commit", func(t *testing.T) {
		_, hash := newSession(t)
		next := "n-" + uuid.NewString()
		if _, err := repo.Rotate(ctx, hash, next, now()); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Rotate(ctx, hash, "x-"+uuid.NewString(), now()); !errors.Is(err, domain.ErrRefreshTokenReused) {
			t.Fatalf("reuse err = %v; want ErrRefreshTokenReused", err)
		}
		if _, err := repo.Rotate(ctx, next, "y-"+uuid.NewString(), now()); !errors.Is(err, domain.ErrRefreshTokenReused) {
			t.Fatalf("pengganti setelah reuse err = %v; want ErrRefreshTokenReused (family dicabut)", err)
		}
	})
}

// Race logout/logout-all vs Rotate (READ COMMITTED). Urutan dipaksa: Rotate antre lebih dulu di
// baris token, logout antre sesudahnya, lalu baris dilepas. Rotate menyisipkan token pengganti
// dan commit; logout harus tetap mencabutnya — sesi tidak boleh hidup setelah logout sukses.
func TestLogoutVsRotate_Postgres(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewRefreshTokenRepository(pool)
	for _, c := range []struct {
		name   string
		logout func(u domain.User, hash string) error
	}{
		{"logout", func(_ domain.User, hash string) error { return repo.RevokeFamilyByTokenHash(ctx, hash) }},
		{"logout-all", func(u domain.User, _ string) error { return repo.RevokeAllForUser(ctx, u.ID) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, hash := newSession(t)
			next := "n-" + uuid.NewString()
			holder, release := holdTokenRow(t, hash)
			rotated := async(func() error { _, err := repo.Rotate(ctx, hash, next, time.Now()); return err })
			waitLockWaiters(t, holder, 1)
			loggedOut := async(func() error { return c.logout(u, hash) })
			waitLockWaiters(t, holder, 2)
			release()

			if err := <-rotated; err != nil {
				t.Fatalf("rotate: %v", err)
			}
			if err := <-loggedOut; err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			var active int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND NOT revoked`, u.ID).Scan(&active); err != nil {
				t.Fatal(err)
			}
			if active != 0 {
				_, err := repo.Rotate(ctx, next, "z-"+uuid.NewString(), time.Now())
				t.Fatalf("%d token masih aktif setelah %s; refresh dengan token pengganti: err=%v — sesi lolos dari logout", active, c.name, err)
			}
		})
	}
}
