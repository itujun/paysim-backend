package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// registerTestUser membuat user lewat alur register asli agar data konsisten.
func registerTestUser(t *testing.T, e *testEnv, email, pw string) *domain.User {
	t.Helper()
	u, err := e.svc.RegisterUser(context.Background(), RegisterUserInput{Email: email, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLogin_Success(t *testing.T) {
	e := newEnv(t, Config{})
	u := registerTestUser(t, e, "budi@mail.com", "rahasia123")

	res, err := e.svc.Login(context.Background(), LoginInput{Email: "  BUDI@mail.com ", Password: "rahasia123"})
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != u.ID {
		t.Errorf("user salah: %+v", res.User)
	}
	if res.AccessToken != "access:"+u.ID.String()+":user" || !res.AccessExpiresAt.Equal(testAccessExp) {
		t.Errorf("access token = %q exp %v", res.AccessToken, res.AccessExpiresAt)
	}
	if !strings.HasPrefix(res.RefreshToken, refreshTokenPrefix) || !res.RefreshExpiresAt.Equal(testNow.Add(testRefreshTTL)) {
		t.Errorf("refresh token = %q exp %v", res.RefreshToken, res.RefreshExpiresAt)
	}

	if len(e.refresh.Tokens()) != 1 {
		t.Fatalf("refresh token tersimpan = %d; want 1", len(e.refresh.Tokens()))
	}
	stored := e.refresh.Tokens()[0]
	if stored.TokenHash != randtoken.Hash(res.RefreshToken) || stored.UserID != u.ID || stored.Revoked {
		t.Errorf("refresh token tersimpan salah: %+v", stored)
	}
	if stored.FamilyID.Version() != 7 {
		t.Errorf("family_id harus UUIDv7 baru: %v", stored.FamilyID)
	}
}

// Setiap login = sesi (family) baru, mis. login dari HP dan laptop.
func TestLogin_EachLoginStartsNewFamily(t *testing.T) {
	e := newEnv(t, Config{})
	registerTestUser(t, e, "budi@mail.com", "rahasia123")
	in := LoginInput{Email: "budi@mail.com", Password: "rahasia123"}

	a, err1 := e.svc.Login(context.Background(), in)
	b, err2 := e.svc.Login(context.Background(), in)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if a.RefreshToken == b.RefreshToken || e.refresh.Tokens()[0].FamilyID == e.refresh.Tokens()[1].FamilyID {
		t.Fatal("dua login harus menghasilkan token & family berbeda")
	}
}

func TestLogin_WrongPassword(t *testing.T) {
	e := newEnv(t, Config{})
	registerTestUser(t, e, "budi@mail.com", "rahasia123")

	_, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "salah12345"})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v", err)
	}
	if len(e.refresh.Tokens()) != 0 {
		t.Fatal("login gagal tidak boleh menerbitkan refresh token")
	}
}

// Email tidak terdaftar → error SAMA dengan password salah, dan Argon2 tetap dijalankan
// terhadap dummy hash (anti user-enumeration via timing).
func TestLogin_UnknownEmailRunsDummyVerify(t *testing.T) {
	e := newEnv(t, Config{})

	_, err := e.svc.Login(context.Background(), LoginInput{Email: "hantu@mail.com", Password: "rahasia123"})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v; want ErrInvalidCredentials", err)
	}
	if len(e.hasher.verified) != 1 || e.hasher.verified[0] != e.svc.dummyHash {
		t.Fatalf("Verify terhadap dummy hash harus dijalankan tepat sekali: %v", e.hasher.verified)
	}
}

func TestLogin_InactiveAccount(t *testing.T) {
	e := newEnv(t, Config{})
	u := registerTestUser(t, e, "budi@mail.com", "rahasia123")
	u.IsActive = false
	e.users.Update(*u)

	// Password salah → tetap INVALID_CREDENTIALS: status akun tidak bocor ke orang tanpa password.
	if _, err := e.svc.Login(context.Background(), LoginInput{Email: u.Email, Password: "salah12345"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("password salah: err = %v", err)
	}
	if _, err := e.svc.Login(context.Background(), LoginInput{Email: u.Email, Password: "rahasia123"}); !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("password benar: err = %v; want domain.ErrAccountInactive", err)
	}
	if len(e.refresh.Tokens()) != 0 {
		t.Fatal("akun nonaktif tidak boleh mendapat refresh token")
	}
}

func TestLogin_InputGuards(t *testing.T) {
	e := newEnv(t, Config{})
	registerTestUser(t, e, "budi@mail.com", "rahasia123")

	for _, in := range []LoginInput{{Email: "", Password: "x"}, {Email: "budi@mail.com", Password: ""}} {
		if _, err := e.svc.Login(context.Background(), in); !errors.Is(err, ErrValidation) {
			t.Errorf("%+v: err = %v; want ErrValidation", in, err)
		}
	}

	_, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: strings.Repeat("a", 129)})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("password kepanjangan: err = %v", err)
	}
	if len(e.hasher.verified) != 0 {
		t.Fatal("password kepanjangan tidak boleh sampai ke Argon2")
	}
}

func TestLogin_ContextCanceled(t *testing.T) {
	e := newEnv(t, Config{})
	registerTestUser(t, e, "budi@mail.com", "rahasia123")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, email := range []string{"budi@mail.com", "hantu@mail.com"} {
		if _, err := e.svc.Login(ctx, LoginInput{Email: email, Password: "rahasia123"}); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v; want context.Canceled", email, err)
		}
	}
}

func TestCurrentUser(t *testing.T) {
	e := newEnv(t, Config{})
	u := registerTestUser(t, e, "budi@mail.com", "rahasia123")

	got, err := e.svc.CurrentUser(context.Background(), u.ID)
	if err != nil || got.ID != u.ID {
		t.Fatalf("got %+v err %v", got, err)
	}

	if _, err := e.svc.CurrentUser(context.Background(), uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("user tidak ada: err = %v", err)
	}

	u.IsActive = false
	e.users.Update(*u)
	if _, err := e.svc.CurrentUser(context.Background(), u.ID); !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("user nonaktif: err = %v", err)
	}
}

// Kegagalan infrastruktur harus diteruskan apa adanya (→ 500/503 di handler), tidak pernah
// tertelan menjadi sukses atau berubah jadi error bisnis seperti INVALID_CREDENTIALS.
func TestLogin_InfraErrorsPropagate(t *testing.T) {
	boom := errors.New("infra down")
	cases := map[string]func(e *testEnv){
		"lookup user gagal":          func(e *testEnv) { e.users.getErr = boom },
		"simpan refresh token gagal": func(e *testEnv) { e.refresh.createErr = boom },
		"tanda tangan JWT gagal":     func(e *testEnv) { e.tokens.err = boom },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Config{})
			registerTestUser(t, e, "budi@mail.com", "rahasia123")
			breakIt(e)

			s, err := e.svc.Login(context.Background(), LoginInput{Email: "budi@mail.com", Password: "rahasia123"})
			if !errors.Is(err, boom) || s != nil {
				t.Fatalf("Login = %v, %v; want error infra diteruskan", s, err)
			}
		})
	}
}

func TestRegisterMerchant_RepositoryErrorPropagates(t *testing.T) {
	e := newEnv(t, Config{})
	e.users.err = errors.New("db down")
	if _, err := e.svc.RegisterMerchant(context.Background(), validMerchantInput()); !errors.Is(err, e.users.err) {
		t.Fatalf("err = %v", err)
	}
}

// Startup gagal cepat bila dummy hash (perlindungan timing) tidak bisa dibuat.
func TestNewService_FailsWhenDummyHashFails(t *testing.T) {
	boom := errors.New("hasher rusak")
	svc, err := NewService(Deps{Hasher: &fakeHasher{hashErr: boom}}, Config{})
	if !errors.Is(err, boom) || svc != nil {
		t.Fatalf("NewService = %v, %v; want error", svc, err)
	}
}

func TestValidationError_Message(t *testing.T) {
	ve := &ValidationError{Field: "password", Message: "terlalu pendek"}
	if ve.Error() != "password: terlalu pendek" || !errors.Is(ve, ErrValidation) {
		t.Fatalf("Error() = %q, Is(ErrValidation) = %v", ve.Error(), errors.Is(ve, ErrValidation))
	}
}
