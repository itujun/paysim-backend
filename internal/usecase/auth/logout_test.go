package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// Logout hanya mematikan sesi di perangkat itu; sesi perangkat lain tetap hidup.
func TestLogout_RevokesOnlyThatSession(t *testing.T) {
	e := newEnv(t, Config{})
	phone := loginTestUser(t, e)
	laptop, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "rahasia123"})
	if err != nil {
		t.Fatal(err)
	}
	// Rotasi dulu: logout memakai token terbaru, family yang sama harus tercabut seluruhnya.
	phone2, err := e.svc.Refresh(context.Background(), phone.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}

	if err := e.svc.Logout(context.Background(), phone2.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(context.Background(), phone2.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("sesi yang di-logout tidak boleh bisa refresh: %v", err)
	}
	if _, err := e.svc.Refresh(context.Background(), laptop.RefreshToken); err != nil {
		t.Fatalf("sesi laptop harus tetap hidup: %v", err)
	}
}

func TestLogout_Idempotent(t *testing.T) {
	e := newEnv(t, Config{})
	s := loginTestUser(t, e)

	for _, tok := range []string{"", "prt_tidak_dikenal", s.RefreshToken, s.RefreshToken} {
		if err := e.svc.Logout(context.Background(), tok); err != nil {
			t.Fatalf("Logout(%q) = %v; logout harus selalu sukses", tok, err)
		}
	}
}

func TestLogoutAll_RevokesEverySessionOfUserOnly(t *testing.T) {
	e := newEnv(t, Config{})
	phone := loginTestUser(t, e)
	laptop, _ := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "rahasia123"})
	registerTestUser(t, e, "siti@mail.com", "rahasia123")
	other, _ := e.svc.Login(context.Background(), LoginInput{Email: "siti@mail.com", Password: "rahasia123"})

	if err := e.svc.LogoutAll(context.Background(), phone.User.ID); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Session{"phone": phone, "laptop": laptop} {
		if _, err := e.svc.Refresh(context.Background(), s.RefreshToken); err == nil {
			t.Errorf("sesi %s harus tercabut", name)
		}
	}
	if _, err := e.svc.Refresh(context.Background(), other.RefreshToken); err != nil {
		t.Fatalf("sesi user lain tidak boleh terdampak: %v", err)
	}
	if err := e.svc.LogoutAll(context.Background(), uuid.Must(uuid.NewV7())); err != nil {
		t.Fatalf("user tanpa sesi tetap sukses: %v", err)
	}
}
