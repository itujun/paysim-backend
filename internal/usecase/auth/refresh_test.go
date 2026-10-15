package auth

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// loginTestUser: register + login, mengembalikan sesi awal.
func loginTestUser(t *testing.T, e *testEnv) *Session {
	t.Helper()
	registerTestUser(t, e, "budi@mail.com", "rahasia123")
	s, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "rahasia123"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRefresh_RotatesToken(t *testing.T) {
	e := newEnv(t, Config{})
	first := loginTestUser(t, e)

	e.svc.now = func() time.Time { return testNow.Add(time.Hour) } // refresh 1 jam kemudian
	second, err := e.svc.Refresh(context.Background(), first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}

	if second.RefreshToken == first.RefreshToken || second.AccessToken == "" || second.User.ID != first.User.ID {
		t.Fatalf("sesi baru tidak valid: %+v", second)
	}
	oldTok, newTok := tokenByHash(t, e.refresh, randtoken.Hash(first.RefreshToken)), tokenByHash(t, e.refresh, randtoken.Hash(second.RefreshToken))
	if !oldTok.Revoked || newTok.Revoked {
		t.Errorf("lama harus revoked, baru aktif: old=%v new=%v", oldTok.Revoked, newTok.Revoked)
	}
	if newTok.FamilyID != oldTok.FamilyID {
		t.Error("token hasil rotasi harus satu family")
	}
	// Umur sesi absolut: expiry diwarisi, tidak bergeser +1 jam.
	if !second.RefreshExpiresAt.Equal(first.RefreshExpiresAt) || !newTok.ExpiresAt.Equal(oldTok.ExpiresAt) {
		t.Errorf("expiry harus diwarisi: %v → %v", first.RefreshExpiresAt, second.RefreshExpiresAt)
	}
}

func TestRefresh_ChainOfRotations(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)
	for i := range 5 {
		next, err := e.svc.Refresh(context.Background(), s.RefreshToken)
		if err != nil {
			t.Fatalf("rotasi ke-%d: %v", i+1, err)
		}
		s = next
	}
	if len(e.refresh.Tokens()) != 6 {
		t.Fatalf("token tersimpan = %d; want 6 (1 login + 5 rotasi)", len(e.refresh.Tokens()))
	}
}

// Skenario pencurian: token lama dipakai lagi setelah dirotasi → seluruh family dicabut,
// sehingga token terbaru milik pemilik ASLI pun ikut mati (pemilik harus login ulang).
func TestRefresh_ReuseRevokesWholeFamily(t *testing.T) {
	e := newEnv(t, Config{})
	stolen := loginTestUser(t, e)

	legit, err := e.svc.Refresh(context.Background(), stolen.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(context.Background(), stolen.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("reuse: err = %v; want ErrRefreshTokenReused", err)
	}
	if _, err := e.svc.Refresh(context.Background(), legit.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("token terbaru harus ikut tercabut: err = %v", err)
	}
}

// Reuse hanya mencabut family yang bersangkutan — sesi di perangkat lain tetap hidup.
func TestRefresh_ReuseDoesNotAffectOtherSessions(t *testing.T) {
	e := newEnv(t, Config{})
	phone := loginTestUser(t, e)
	laptop, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "rahasia123"})
	if err != nil {
		t.Fatal(err)
	}

	_, _ = e.svc.Refresh(context.Background(), phone.RefreshToken)
	_, _ = e.svc.Refresh(context.Background(), phone.RefreshToken) // reuse di family "phone"

	if _, err := e.svc.Refresh(context.Background(), laptop.RefreshToken); err != nil {
		t.Fatalf("sesi laptop tidak boleh terdampak: %v", err)
	}
}

func TestRefresh_Expired(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)

	e.svc.now = func() time.Time { return testNow.Add(testRefreshTTL) }
	if _, err := e.svc.Refresh(context.Background(), s.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenExpired) {
		t.Fatalf("err = %v; want ErrRefreshTokenExpired", err)
	}
}

func TestRefresh_InvalidToken(t *testing.T) {
	e := newEnv(t, Config{})
	loginTestUser(t, e)
	for _, tok := range []string{"", "prt_tidak_pernah_diterbitkan"} {
		if _, err := e.svc.Refresh(context.Background(), tok); !errors.Is(err, ErrRefreshTokenInvalid) {
			t.Errorf("%q: err = %v; want ErrRefreshTokenInvalid", tok, err)
		}
	}
}

func TestRefresh_InactiveUserRevokesSession(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)
	u := e.users.mustGet(t, "budi@mail.com")
	u.IsActive = false
	e.users.Update(u)

	if _, err := e.svc.Refresh(context.Background(), s.RefreshToken); !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("err = %v; want domain.ErrAccountInactive", err)
	}
	for _, tok := range e.refresh.Tokens() {
		if !tok.Revoked {
			t.Fatal("semua token sesi akun nonaktif harus dicabut, termasuk hasil rotasi")
		}
	}
}

// Meniru frontend yang lupa single-flight: N refresh serentak dengan token sama.
// Tepat satu yang boleh berhasil; sisanya terdeteksi reuse.
func TestRefresh_ConcurrentSameToken(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)

	const n = 20
	var wg sync.WaitGroup
	results := make(chan error, n)
	for range n {
		wg.Go(func() {
			_, err := e.svc.Refresh(context.Background(), s.RefreshToken)
			results <- err
		})
	}
	wg.Wait()
	close(results)

	var ok, reused int
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrRefreshTokenReused):
			reused++
		default:
			t.Errorf("error tak terduga: %v", err)
		}
	}
	if ok != 1 || reused != n-1 {
		t.Fatalf("berhasil=%d reuse=%d; want 1 & %d", ok, reused, n-1)
	}
}

// Regresi celah T1.4: setelah Rotate COMMIT tidak boleh ada akses DB lagi. Jika ada dan gagal,
// token lama sudah revoked tapi token baru tidak sampai ke klien → retry = "reuse" → sesi sah mati.
// Di sini GetByID dibuat selalu gagal: Refresh tetap harus berhasil karena tidak memakainya.
func TestRefresh_NoDBAccessAfterRotateCommit(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)
	e.users.getErr = errors.New("db blip")

	next, err := e.svc.Refresh(context.Background(), s.RefreshToken)
	if err != nil {
		t.Fatalf("refresh tidak boleh bergantung pada query setelah commit: %v", err)
	}
	if next.User.Email != "budi@mail.com" || next.User.Role != domain.RoleUser {
		t.Errorf("data pemilik harus berasal dari transaksi rotasi: %+v", next.User)
	}
}

// Role terbaru (bukan dari sesi lama) yang masuk ke access token baru.
func TestRefresh_UsesLatestRole(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)
	u := e.users.mustGet(t, "budi@mail.com")
	u.Role = domain.RoleAdmin
	e.users.Update(u)

	next, err := e.svc.Refresh(context.Background(), s.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if next.AccessToken != "access:"+u.ID.String()+":admin" {
		t.Fatalf("access token harus memakai role terbaru: %q", next.AccessToken)
	}
}

// Urutan cek: reuse menang atas akun nonaktif (alarm pencurian tetap tercatat sebagai reuse).
func TestRefresh_ReuseCheckedBeforeInactive(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)
	if _, err := e.svc.Refresh(context.Background(), s.RefreshToken); err != nil {
		t.Fatal(err)
	}
	u := e.users.mustGet(t, "budi@mail.com")
	u.IsActive = false
	e.users.Update(u)

	if _, err := e.svc.Refresh(context.Background(), s.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("err = %v; want ErrRefreshTokenReused", err)
	}
}
