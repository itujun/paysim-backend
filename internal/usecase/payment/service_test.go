package payment

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

var fixedNow = time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)

type env struct {
	svc    *Service
	ledger *memory.Ledger
	users  *memory.UserRepository
}

func newEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	l := memory.NewLedger()
	return &env{
		svc: NewService(Deps{Merchants: l.Merchants(), Payments: l.PaymentRequests(),
			Now: func() time.Time { return fixedNow }}, cfg),
		ledger: l,
		users:  memory.NewUserRepository(l),
	}
}

func (e *env) merchant(t *testing.T) domain.Merchant {
	t.Helper()
	u := domain.User{Email: uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	m := domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://toko.test/default"}
	if err := e.users.CreateWithMerchant(context.Background(), &u, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func ptr[T any](v T) *T { return &v }

func TestCreate(t *testing.T) {
	e := newEnv(t, Config{})
	m := e.merchant(t)

	p, err := e.svc.Create(context.Background(), CreateInput{
		MerchantUserID: m.UserID, Amount: 150_000_50, Description: "  Order #42  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.MerchantID != m.ID || p.Amount != 150_000_50 || p.Status != domain.PaymentPending ||
		p.Description == nil || *p.Description != "Order #42" {
		t.Errorf("invoice salah: %+v", p)
	}
	if p.CallbackURL != m.CallbackURL {
		t.Errorf("CallbackURL = %q; want default merchant %q", p.CallbackURL, m.CallbackURL)
	}
	if !p.ExpiresAt.Equal(fixedNow.Add(domain.DefaultPaymentTTL)) {
		t.Errorf("ExpiresAt = %v; want default 24 jam", p.ExpiresAt)
	}
	stored, ok := e.ledger.PaymentRequests().Get(p.ID)
	if !ok || stored.ID != p.ID {
		t.Fatal("invoice tidak tersimpan")
	}
}

func TestCreate_OverridesAndTTL(t *testing.T) {
	e := newEnv(t, Config{RequireHTTPSCallback: true})
	m := e.merchant(t)

	p, err := e.svc.Create(context.Background(), CreateInput{
		MerchantUserID: m.UserID, Amount: 1, Description: "   ",
		CallbackURL: " https://override.test/hook ", ExpiresIn: ptr(int64(300)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.CallbackURL != "https://override.test/hook" || p.Description != nil {
		t.Errorf("override/deskripsi kosong salah: callback=%q desc=%v", p.CallbackURL, p.Description)
	}
	if got := p.ExpiresAt.Sub(p.CreatedAt); got != 5*time.Minute {
		t.Errorf("TTL = %v; want 5m", got)
	}
	// Batas atas inklusif.
	if _, err := e.svc.Create(context.Background(), CreateInput{
		MerchantUserID: m.UserID, Amount: 1, ExpiresIn: ptr(int64(7 * 24 * 3600)),
	}); err != nil {
		t.Fatalf("expires_in 7 hari: %v", err)
	}
}

func TestCreate_Validation(t *testing.T) {
	e := newEnv(t, Config{RequireHTTPSCallback: true})
	m := e.merchant(t)
	cases := []struct {
		name  string
		mod   func(*CreateInput)
		field string
	}{
		{"amount nol", func(in *CreateInput) { in.Amount = 0 }, "amount"},
		{"amount negatif", func(in *CreateInput) { in.Amount = -1 }, "amount"},
		{"deskripsi 256 rune", func(in *CreateInput) { in.Description = strings.Repeat("é", 256) }, "description"},
		{"callback relatif", func(in *CreateInput) { in.CallbackURL = "/hook" }, "callback_url"},
		{"callback http di production", func(in *CreateInput) { in.CallbackURL = "http://toko.test/hook" }, "callback_url"},
		{"expires_in < 5 menit", func(in *CreateInput) { in.ExpiresIn = ptr(int64(299)) }, "expires_in"},
		{"expires_in > 7 hari", func(in *CreateInput) { in.ExpiresIn = ptr(int64(7*24*3600 + 1)) }, "expires_in"},
		{"expires_in nol", func(in *CreateInput) { in.ExpiresIn = ptr(int64(0)) }, "expires_in"},
		{"expires_in negatif", func(in *CreateInput) { in.ExpiresIn = ptr(int64(-60)) }, "expires_in"},
		// Urutan: field pertama yang salah dilaporkan.
		{"amount & callback salah → amount", func(in *CreateInput) { in.Amount, in.CallbackURL = 0, "/x" }, "amount"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := CreateInput{MerchantUserID: m.UserID, Amount: 100}
			tc.mod(&in)
			_, err := e.svc.Create(context.Background(), in)
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != tc.field {
				t.Fatalf("err = %v; want ValidationError %s", err, tc.field)
			}
		})
	}
	if n := e.ledger.PaymentRequests().Count(); n != 0 {
		t.Errorf("%d invoice tersimpan dari input tidak valid", n)
	}
}

func TestCreate_AccountInactive(t *testing.T) {
	e := newEnv(t, Config{})
	m := e.merchant(t)
	e.ledger.SetOwnerActive(m.UserID, false)
	if _, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: m.UserID, Amount: 100}); !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("err = %v; want ErrAccountInactive", err)
	}
	if n := e.ledger.PaymentRequests().Count(); n != 0 {
		t.Errorf("%d invoice tersimpan untuk akun nonaktif", n)
	}
}

func TestCreate_MerchantMissing(t *testing.T) {
	e := newEnv(t, Config{})
	_, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: uuid.Must(uuid.NewV7()), Amount: 100})
	if !errors.Is(err, ErrMerchantMissing) || errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v; want ErrMerchantMissing (bukan ErrNotFound)", err)
	}
}
