package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/usecase/apikey"
	"github.com/itujun/paysim-backend/pkg/randtoken"
	"github.com/itujun/paysim-backend/pkg/secretbox"
)

// testEnv mengumpulkan service beserta semua fake-nya agar test bisa memeriksa efek samping.
type testEnv struct {
	svc     *Service
	users   *fakeUserRepo
	refresh *fakeRefreshRepo
	tokens  *fakeTokenIssuer
	hasher  *fakeHasher
}

var (
	testNow       = time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	testAccessExp = testNow.Add(15 * time.Minute)
)

const testRefreshTTL = 7 * 24 * time.Hour

func newEnv(t *testing.T, cfg Config) *testEnv {
	t.Helper()
	cfg.RefreshTTL = testRefreshTTL
	e := &testEnv{users: newFakeUserRepo(), hasher: &fakeHasher{}, tokens: &fakeTokenIssuer{exp: testAccessExp}}
	e.refresh = &fakeRefreshRepo{RefreshTokenRepository: memory.NewRefreshTokenRepository(e.users.UserRepository)}
	svc, err := NewService(Deps{
		Users: e.users, RefreshTokens: e.refresh, Hasher: e.hasher, Tokens: e.tokens, Secrets: testCipher(t),
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc.now = func() time.Time { return testNow }
	e.svc = svc
	return e
}

// newTestService: pintasan untuk test register yang hanya butuh repo user.
func newTestService(t *testing.T, cfg Config) (*Service, *fakeUserRepo) {
	t.Helper()
	e := newEnv(t, cfg)
	return e.svc, e.users
}

func TestRegisterUser_Success(t *testing.T) {
	svc, repo := newTestService(t, Config{})

	u, err := svc.RegisterUser(context.Background(), RegisterUserInput{Email: "  Budi@Mail.COM ", Password: "rahasia123"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "budi@mail.com" {
		t.Errorf("email tidak dinormalisasi: %q", u.Email)
	}
	if u.Role != domain.RoleUser || u.PasswordHash != "hashed:rahasia123" {
		t.Errorf("role/hash salah: %+v", u)
	}
	if _, err := repo.Ledger().GetByUserID(context.Background(), u.ID); err != nil {
		t.Errorf("wallet tidak ikut dibuat: %v", err)
	}
}

func TestRegisterUser_DuplicateEmailCaseInsensitive(t *testing.T) {
	svc, _ := newTestService(t, Config{})
	ctx := context.Background()

	if _, err := svc.RegisterUser(ctx, RegisterUserInput{Email: "budi@mail.com", Password: "rahasia123"}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.RegisterUser(ctx, RegisterUserInput{Email: "BUDI@mail.com", Password: "rahasia123"})
	if !errors.Is(err, domain.ErrEmailAlreadyExists) {
		t.Fatalf("err = %v; want ErrEmailAlreadyExists", err)
	}
}

func TestRegisterUser_Validation(t *testing.T) {
	cases := []struct {
		name, email, password, field string
	}{
		{"email kosong", "", "rahasia123", "email"},
		{"email tanpa @", "budi.mail.com", "rahasia123", "email"},
		{"email dengan display name", "Budi <budi@mail.com>", "rahasia123", "email"},
		{"email terlalu panjang", strings.Repeat("a", 250) + "@x.id", "rahasia123", "email"},
		{"password pendek", "budi@mail.com", "abc123", "password"},
		{"password tanpa angka", "budi@mail.com", "rahasiasekali", "password"},
		{"password tanpa huruf", "budi@mail.com", "1234567890", "password"},
		{"password terlalu panjang", "budi@mail.com", strings.Repeat("a1", 65), "password"},
		{"dua field salah → field pertama", "salah", "pendek", "email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo := newTestService(t, Config{})
			_, err := svc.RegisterUser(context.Background(), RegisterUserInput{Email: tc.email, Password: tc.password})

			var ve *domain.ValidationError
			if !errors.As(err, &ve) || !errors.Is(err, domain.ErrValidation) || ve.Field != tc.field {
				t.Fatalf("err = %v; want ValidationError field %q", err, tc.field)
			}
			if repo.Count() != 0 {
				t.Fatal("input tidak valid tidak boleh sampai ke repository")
			}
		})
	}
}

func TestRegisterUser_PasswordLengthCountsRunes(t *testing.T) {
	svc, _ := newTestService(t, Config{})
	// 8 rune tapi 16 byte — harus lolos (batas dihitung per karakter, bukan byte).
	if _, err := svc.RegisterUser(context.Background(), RegisterUserInput{Email: "a@b.id", Password: "ééééééé1"}); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterUser_RepositoryErrorPropagates(t *testing.T) {
	svc, repo := newTestService(t, Config{})
	repo.err = errors.New("db down")
	if _, err := svc.RegisterUser(context.Background(), RegisterUserInput{Email: "a@b.id", Password: "rahasia123"}); !errors.Is(err, repo.err) {
		t.Fatalf("err = %v", err)
	}
}

func validMerchantInput() RegisterMerchantInput {
	return RegisterMerchantInput{
		Email:        "Toko@Mail.com",
		Password:     "rahasia123",
		BusinessName: "  Toko Maju  ",
		CallbackURL:  "https://toko.id/webhook",
	}
}

func TestRegisterMerchant_Success(t *testing.T) {
	svc, repo := newTestService(t, Config{RequireHTTPSCallback: true})

	res, err := svc.RegisterMerchant(context.Background(), validMerchantInput())
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Role != domain.RoleMerchant || res.User.Email != "toko@mail.com" {
		t.Errorf("user salah: %+v", res.User)
	}
	if res.Merchant.UserID != res.User.ID || res.Merchant.BusinessName != "Toko Maju" {
		t.Errorf("merchant salah: %+v", res.Merchant)
	}
	if !strings.HasPrefix(res.APIKey, apikey.Prefix) {
		t.Errorf("API key tanpa prefix: %q", res.APIKey)
	}
	// Yang tersimpan hanya hash; hash harus cocok dengan plaintext yang dikembalikan.
	stored, _ := repo.MerchantOf(res.User.ID)
	if stored.APIKeyHash != randtoken.Hash(res.APIKey) || strings.Contains(stored.APIKeyHash, res.APIKey) {
		t.Error("API key hash tidak sesuai / plaintext tersimpan")
	}
	// Secret webhook: plaintext hanya di response; tersimpan terenkripsi dan bisa dibuka kembali.
	if !strings.HasPrefix(res.WebhookSecret, domain.WebhookSecretPrefix) || len(res.WebhookSecret) < 40 {
		t.Errorf("webhook secret = %q", res.WebhookSecret)
	}
	if bytes.Contains(stored.WebhookSecretEnc, []byte(res.WebhookSecret)) {
		t.Error("webhook secret tersimpan plaintext")
	}
	if plain, err := testCipher(t).Open(stored.WebhookSecretEnc); err != nil || string(plain) != res.WebhookSecret {
		t.Errorf("secret tersimpan tidak bisa dibuka ke nilai yang dikembalikan: %q %v", plain, err)
	}
}

func TestRegisterMerchant_WithoutCipherFailsClosed(t *testing.T) {
	e := newEnv(t, Config{})
	e.svc.secrets = nil
	if _, err := e.svc.RegisterMerchant(context.Background(), validMerchantInput()); err == nil {
		t.Fatal("register tanpa SecretCipher berhasil — merchant tersimpan tanpa secret")
	}
	if e.users.Count() != 0 {
		t.Error("user tersimpan walau register gagal")
	}
}

func testCipher(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{7}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestRegisterMerchant_APIKeyUnique(t *testing.T) {
	svc, _ := newTestService(t, Config{})
	ctx := context.Background()
	a, b := validMerchantInput(), validMerchantInput()
	b.Email = "lain@mail.com"

	ra, err1 := svc.RegisterMerchant(ctx, a)
	rb, err2 := svc.RegisterMerchant(ctx, b)
	if err1 != nil || err2 != nil || ra.APIKey == rb.APIKey {
		t.Fatalf("API key harus unik: %v %v", err1, err2)
	}
}

func TestRegisterMerchant_Validation(t *testing.T) {
	cases := []struct {
		name   string
		cfg    Config
		mutate func(*RegisterMerchantInput)
		field  string
	}{
		{"business name kosong", Config{}, func(in *RegisterMerchantInput) { in.BusinessName = "   " }, "business_name"},
		{"business name terlalu panjang", Config{}, func(in *RegisterMerchantInput) { in.BusinessName = strings.Repeat("x", 101) }, "business_name"},
		{"callback kosong", Config{}, func(in *RegisterMerchantInput) { in.CallbackURL = "" }, "callback_url"},
		{"callback relatif", Config{}, func(in *RegisterMerchantInput) { in.CallbackURL = "/webhook" }, "callback_url"},
		{"callback ftp", Config{}, func(in *RegisterMerchantInput) { in.CallbackURL = "ftp://toko.id/x" }, "callback_url"},
		{"callback dengan kredensial", Config{}, func(in *RegisterMerchantInput) { in.CallbackURL = "https://u:p@toko.id/x" }, "callback_url"},
		{"callback http di production", Config{RequireHTTPSCallback: true}, func(in *RegisterMerchantInput) { in.CallbackURL = "http://toko.id/x" }, "callback_url"},
		{"password lemah", Config{}, func(in *RegisterMerchantInput) { in.Password = "lemah" }, "password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo := newTestService(t, tc.cfg)
			in := validMerchantInput()
			tc.mutate(&in)

			_, err := svc.RegisterMerchant(context.Background(), in)
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != tc.field {
				t.Fatalf("err = %v; want ValidationError field %q", err, tc.field)
			}
			if repo.Count() != 0 {
				t.Fatal("input tidak valid tidak boleh sampai ke repository")
			}
		})
	}
}

func TestRegisterMerchant_HTTPCallbackAllowedOutsideProduction(t *testing.T) {
	svc, _ := newTestService(t, Config{RequireHTTPSCallback: false})
	in := validMerchantInput()
	in.CallbackURL = "http://localhost:9000/webhook"
	if _, err := svc.RegisterMerchant(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

// Request yang ditinggal client tidak boleh menyimpan apa pun.
func TestRegister_ContextCanceledStopsBeforeSaving(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	svc, repo := newTestService(t, Config{})
	if _, err := svc.RegisterUser(canceled, RegisterUserInput{Email: "a@b.id", Password: "rahasia123"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RegisterUser err = %v", err)
	}
	if _, err := svc.RegisterMerchant(canceled, validMerchantInput()); !errors.Is(err, context.Canceled) {
		t.Fatalf("RegisterMerchant err = %v", err)
	}
	if repo.Count() != 0 {
		t.Fatal("tidak boleh ada user tersimpan")
	}
}

func TestRegisterAdmin(t *testing.T) {
	e := newEnv(t, Config{})
	admins := memory.NewUserRepository(memory.NewLedger())
	e.svc.admins = admins
	u, err := e.svc.RegisterAdmin(context.Background(), "  Ops@PaySim.ID ", "rahasia123")
	if err != nil || u.Role != domain.RoleAdmin || u.Email != "ops@paysim.id" || u.PasswordHash == "" || u.PasswordHash == "rahasia123" {
		t.Fatalf("admin = %+v err %v", u, err)
	}
	if _, err := e.svc.RegisterAdmin(context.Background(), "ops@paysim.id", "rahasia123"); !errors.Is(err, domain.ErrEmailAlreadyExists) {
		t.Errorf("duplikat: %v", err)
	}
	for _, pw := range []string{"pendek1", "tanpaangka"} {
		if _, err := e.svc.RegisterAdmin(context.Background(), "x@paysim.id", pw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("password %q: %v", pw, err)
		}
	}
	e.svc.admins = nil
	if _, err := e.svc.RegisterAdmin(context.Background(), "y@paysim.id", "rahasia123"); err == nil {
		t.Error("tanpa repo admin: err = nil")
	}
}
