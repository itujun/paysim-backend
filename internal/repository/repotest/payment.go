package repotest

import (
	"bytes"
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
	Settings  domain.MerchantSettingsRepository
	// SetOwnerActive mengubah users.is_active.
	SetOwnerActive func(t *testing.T, userID uuid.UUID, active bool)
	// SetPaid menandai invoice paid langsung (setara UPDATE manual; checkout baru ada di T2.4).
	SetPaid func(t *testing.T, p domain.PaymentRequest, userID uuid.UUID, at time.Time)
}

// SeedPayment menyimpan invoice pending milik m yang dibuat pada createdAt dengan masa berlaku ttl.
func (f PaymentFixture) SeedPayment(t *testing.T, m domain.Merchant, createdAt time.Time, ttl time.Duration) domain.PaymentRequest {
	t.Helper()
	p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
		MerchantID: m.ID, Amount: 1_000, CallbackURL: m.CallbackURL, TTL: ttl,
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Payments.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f PaymentFixture) statusOf(t *testing.T, id uuid.UUID) domain.PaymentRequest {
	t.Helper()
	p, err := f.Payments.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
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

	t.Run("webhook secret: tanpa secret = nil, set → terbaca identik di semua jalur baca", func(t *testing.T) {
		f := factory(t)
		m, key := f.SeedMerchant(t)
		got, err := f.Merchants.GetByID(ctx, m.ID)
		if err != nil || got.WebhookSecretEnc != nil {
			t.Fatalf("merchant tanpa secret: enc=%v err=%v; want nil", got.WebhookSecretEnc, err)
		}
		enc := []byte{1, 0, 255, 7, 42}
		if err := f.Settings.SetWebhookSecret(ctx, m.ID, enc); err != nil {
			t.Fatal(err)
		}
		reads := map[string]func() (domain.Merchant, error){
			"id":      func() (domain.Merchant, error) { return f.Merchants.GetByID(ctx, m.ID) },
			"user":    func() (domain.Merchant, error) { return f.Merchants.GetByUserID(ctx, m.UserID) },
			"api key": func() (domain.Merchant, error) { return f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash(key)) },
		}
		for name, read := range reads {
			if got, err := read(); err != nil || !bytes.Equal(got.WebhookSecretEnc, enc) {
				t.Errorf("via %s: enc=%v err=%v", name, got.WebhookSecretEnc, err)
			}
		}
		if err := f.Settings.SetWebhookSecret(ctx, uuid.Must(uuid.NewV7()), enc); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("merchant asing: %v", err)
		}
	})

	t.Run("API key & callback: key lama tidak lagi ditemukan, callback baru terbaca", func(t *testing.T) {
		f := factory(t)
		m, oldKey := f.SeedMerchant(t)
		bystander, bystanderKey := f.SeedMerchant(t)
		newHash := randtoken.Hash(randtoken.New("psk_sb_"))
		if err := f.Settings.SetAPIKeyHash(ctx, m.ID, newHash); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash(oldKey)); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("key lama: %v; want ErrNotFound", err)
		}
		if got, err := f.Merchants.GetByAPIKeyHash(ctx, newHash); err != nil || got.ID != m.ID {
			t.Errorf("key baru: %v %v", got.ID, err)
		}
		if err := f.Settings.SetCallbackURL(ctx, m.ID, "https://baru.test/hook"); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.Merchants.GetByUserID(ctx, m.UserID); got.CallbackURL != "https://baru.test/hook" {
			t.Errorf("callback = %q", got.CallbackURL)
		}
		// Merchant lain tidak tersentuh (UPDATE wajib per baris).
		if got, err := f.Merchants.GetByAPIKeyHash(ctx, randtoken.Hash(bystanderKey)); err != nil || got.ID != bystander.ID || got.CallbackURL != bystander.CallbackURL {
			t.Errorf("merchant lain ikut berubah: %+v %v", got, err)
		}
		asing := uuid.Must(uuid.NewV7())
		if err := f.Settings.SetAPIKeyHash(ctx, asing, newHash+"x"); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("api key merchant asing: %v", err)
		}
		if err := f.Settings.SetCallbackURL(ctx, asing, "https://x.test"); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("callback merchant asing: %v", err)
		}
	})

	t.Run("webhook secret dari register tersimpan", func(t *testing.T) {
		f := factory(t)
		enc := []byte{9, 8, 7}
		u := domain.User{Email: "m-" + uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
		m := domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://x.test", WebhookSecretEnc: enc}
		if err := f.Users.CreateWithMerchant(ctx, &u, &m); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Merchants.GetByID(ctx, m.ID); err != nil || !bytes.Equal(got.WebhookSecretEnc, enc) {
			t.Fatalf("enc=%v err=%v; want %v", got.WebhookSecretEnc, err, enc)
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

	// Scanner global (semua merchant): `now` diambil jauh di masa lalu agar invoice subtest lain
	// (dibuat dengan waktu nyata) tidak pernah jatuh tempo, dan subtest ini menguras invoice jatuh
	// temponya sendiri sebelum selesai.
	t.Run("ExpireDue: jatuh tempo saja, paling lama dulu, batas inklusif, batch", func(t *testing.T) {
		f := factory(t)
		m, _ := f.SeedMerchant(t)
		now := time.Date(2001, 1, 1, 12, 0, 0, 0, time.UTC)
		ttl := domain.MinPaymentTTL
		// Disisipkan dari yang paling BARU lewat, agar urutan fisik ≠ urutan expires_at.
		lewat1j := f.SeedPayment(t, m, now.Add(-time.Hour-ttl), ttl)
		lewat2j := f.SeedPayment(t, m, now.Add(-2*time.Hour-ttl), ttl)
		tepat := f.SeedPayment(t, m, now.Add(-ttl), ttl) // expires_at == now → kedaluwarsa
		belum := f.SeedPayment(t, m, now.Add(-ttl+time.Microsecond), ttl)
		lunas := f.SeedPayment(t, m, now.Add(-3*time.Hour-ttl), ttl)
		f.SetPaid(t, lunas, m.UserID, now.Add(-3*time.Hour-ttl+time.Minute))

		n, err := f.Payments.ExpireDue(ctx, now, 2)
		if err != nil || n != 2 {
			t.Fatalf("batch 2: n=%d err=%v; want 2", n, err)
		}
		for name, p := range map[string]domain.PaymentRequest{"lewat 2 jam": lewat2j, "lewat 1 jam": lewat1j} {
			if got := f.statusOf(t, p.ID); got.Status != domain.PaymentExpired || !got.UpdatedAt.Equal(now) {
				t.Errorf("%s: status %s updated_at %v; want expired @ now (paling lama lewat diproses dulu)", name, got.Status, got.UpdatedAt)
			}
		}
		if got := f.statusOf(t, tepat.ID); got.Status != domain.PaymentPending {
			t.Fatalf("tepat di batas ikut batch pertama (urutan expires_at salah): %s", got.Status)
		}

		if n, err := f.Payments.ExpireDue(ctx, now, 10); err != nil || n != 1 {
			t.Fatalf("batch kedua: n=%d err=%v; want 1 (tepat di batas)", n, err)
		}
		if n, err := f.Payments.ExpireDue(ctx, now, 10); err != nil || n != 0 {
			t.Fatalf("putaran ulang: n=%d err=%v; want 0 (idempoten)", n, err)
		}
		want := map[string]struct {
			p    domain.PaymentRequest
			want domain.PaymentStatus
		}{
			"tepat di batas": {tepat, domain.PaymentExpired},
			"belum lewat":    {belum, domain.PaymentPending},
			"sudah paid":     {lunas, domain.PaymentPaid},
		}
		for name, tc := range want {
			if got := f.statusOf(t, tc.p.ID); got.Status != tc.want {
				t.Errorf("%s: status %s; want %s", name, got.Status, tc.want)
			}
		}
		if _, err := f.Payments.ExpireDue(ctx, now, 0); err == nil {
			t.Error("limit 0: err = nil")
		}
	})

	t.Run("ListForMerchant: terbaru dulu, keyset cursor, hanya milik merchant, seri created_at dipecah id", func(t *testing.T) {
		f := factory(t)
		m, _ := f.SeedMerchant(t)
		other, _ := f.SeedMerchant(t)
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := range 5 {
			// Dua invoice terakhir berbagi created_at: urutan jatuh ke id (desc).
			at := base.Add(time.Duration(min(i, 3)) * time.Minute)
			f.SeedPayment(t, m, at, time.Hour)
		}
		f.SeedPayment(t, other, base.Add(time.Hour), time.Hour)

		var got []domain.MerchantPayment
		var after *domain.Cursor
		for range 4 {
			page, err := f.Payments.ListForMerchant(ctx, m.ID, domain.MerchantPaymentFilter{After: after, Limit: 2})
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, page...)
			if len(page) < 2 {
				break
			}
			last := page[len(page)-1]
			after = &domain.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		if len(got) != 5 {
			t.Fatalf("%d invoice; want 5 (tanpa duplikat/terlewat, tanpa milik merchant lain)", len(got))
		}
		for i := 1; i < len(got); i++ {
			a, b := got[i-1], got[i]
			if c := a.CreatedAt.Compare(b.CreatedAt); c < 0 || (c == 0 && bytes.Compare(a.ID[:], b.ID[:]) < 0) {
				t.Fatalf("urutan salah di #%d: %v/%s lalu %v/%s", i, a.CreatedAt, a.ID, b.CreatedAt, b.ID)
			}
			if got[i].LastWebhook != nil {
				t.Errorf("invoice belum dibayar punya webhook: %+v", got[i].LastWebhook)
			}
		}
		if _, err := f.Payments.ListForMerchant(ctx, m.ID, domain.MerchantPaymentFilter{Limit: 0}); err == nil {
			t.Error("limit 0 diterima")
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
