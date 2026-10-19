package repotest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// PaymentFixture: repository merchant & payment request dari satu implementasi (memory/Postgres).
type PaymentFixture struct {
	Users     domain.UserRepository
	Merchants domain.MerchantReader
	Payments  domain.PaymentRequestRepository
	// SetOwnerActive mengubah users.is_active.
	SetOwnerActive func(t *testing.T, userID uuid.UUID, active bool)
}

// SeedMerchant mendaftarkan merchant baru (users + merchants atomik) dan mengembalikan API key mentahnya.
func (f PaymentFixture) SeedMerchant(t *testing.T) (domain.Merchant, string) {
	t.Helper()
	key := randtoken.New("psk_sb_")
	u := domain.User{Email: "m-" + uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	m := domain.Merchant{BusinessName: "Toko", APIKeyHash: randtoken.Hash(key), CallbackURL: "https://toko.test/hook"}
	if err := f.Users.CreateWithMerchant(context.Background(), &u, &m); err != nil {
		t.Fatal(err)
	}
	return m, key
}

// RunPaymentRepoContract: perilaku yang wajib identik antara memory & Postgres.
func RunPaymentRepoContract(t *testing.T, factory func(t *testing.T) PaymentFixture) {
	ctx := context.Background()

	t.Run("merchant dibaca lewat user & API key, status pemilik ikut", func(t *testing.T) {
		f := factory(t)
		m, key := f.SeedMerchant(t)
		byUser, err := f.Merchants.GetByUserID(ctx, m.UserID)
		if err != nil {
			t.Fatal(err)
		}
		byKey, err := f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash(key))
		if err != nil {
			t.Fatal(err)
		}
		for name, got := range map[string]domain.Merchant{"user": byUser, "api key": byKey} {
			if got.ID != m.ID || got.UserID != m.UserID || got.CallbackURL != m.CallbackURL ||
				got.APIKeyHash != m.APIKeyHash || got.Balance != 0 || !got.OwnerActive {
				t.Errorf("via %s: %+v; want merchant %s aktif saldo 0", name, got, m.ID)
			}
		}

		f.SetOwnerActive(t, m.UserID, false)
		for name, get := range map[string]func() (domain.Merchant, error){
			"user":    func() (domain.Merchant, error) { return f.Merchants.GetByUserID(ctx, m.UserID) },
			"api key": func() (domain.Merchant, error) { return f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash(key)) },
		} {
			got, err := get()
			if err != nil || got.OwnerActive {
				t.Errorf("via %s setelah nonaktif: OwnerActive=%v err=%v", name, got.OwnerActive, err)
			}
		}
	})

	t.Run("merchant tidak ada → ErrNotFound", func(t *testing.T) {
		f := factory(t)
		if _, err := f.Merchants.GetByUserID(ctx, uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("GetByUserID: %v", err)
		}
		if _, err := f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash("psk_sb_asing")); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("GetByAPIKeyHash: %v", err)
		}
	})

	t.Run("create → GetByID identik (deskripsi ada/tidak, presisi waktu)", func(t *testing.T) {
		f := factory(t)
		m, _ := f.SeedMerchant(t)
		for _, desc := range []string{"Order #42 — kopi ☕", ""} {
			p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
				MerchantID: m.ID, Amount: 25_000_50, Description: desc,
				CallbackURL: "https://override.test/hook", TTL: 30 * time.Minute,
			}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Payments.Create(ctx, p); err != nil {
				t.Fatal(err)
			}
			got, err := f.Payments.GetByID(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !samePayment(got, p) {
				t.Errorf("deskripsi %q: tersimpan %+v; want %+v", desc, got, p)
			}
		}
	})

	t.Run("merchant tidak ada saat create → ErrNotFound", func(t *testing.T) {
		f := factory(t)
		p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
			MerchantID: uuid.Must(uuid.NewV7()), Amount: 100, CallbackURL: "https://x.test",
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Payments.Create(ctx, p); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v; want ErrNotFound", err)
		}
	})

	t.Run("id ganda ditolak, id asing → ErrNotFound", func(t *testing.T) {
		f := factory(t)
		m, _ := f.SeedMerchant(t)
		p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{MerchantID: m.ID, Amount: 100, CallbackURL: "https://x.test"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := f.Payments.Create(ctx, p); err == nil {
			t.Error("create id ganda: err = nil")
		}
		if _, err := f.Payments.GetByID(ctx, uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("GetByID asing: %v", err)
		}
	})

	t.Run("ctx batal", func(t *testing.T) {
		f := factory(t)
		m, _ := f.SeedMerchant(t)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := f.Merchants.GetByUserID(canceled, m.UserID); !errors.Is(err, context.Canceled) {
			t.Errorf("GetByUserID: %v", err)
		}
		p, _ := domain.NewPaymentRequest(domain.NewPaymentRequestParams{MerchantID: m.ID, Amount: 100, CallbackURL: "https://x.test"}, time.Now())
		if err := f.Payments.Create(canceled, p); !errors.Is(err, context.Canceled) {
			t.Errorf("Create: %v", err)
		}
	})
}

func samePayment(a, b domain.PaymentRequest) bool {
	sameDesc := (a.Description == nil) == (b.Description == nil) &&
		(a.Description == nil || *a.Description == *b.Description)
	return a.ID == b.ID && a.MerchantID == b.MerchantID && a.Amount == b.Amount && sameDesc &&
		a.CallbackURL == b.CallbackURL && a.Status == b.Status && a.PaidByUserID == nil && a.PaidAt == nil &&
		a.ExpiresAt.Equal(b.ExpiresAt) && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}
