package repotest

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RefundListFixture: tulis refund lewat tx asli + reader daftar refund dari satu implementasi.
type RefundListFixture struct {
	Tx      domain.TxManager
	Payment PaymentFixture
	Refunds domain.RefundReader
}

// insertRefund: refund untuk invoice p (status gagal bila failure != nil) di tx yang mengunci
// invoice & merchant lebih dulu (kunci induk sebelum INSERT anak).
func (f RefundListFixture) insertRefund(t *testing.T, p domain.PaymentRequest, failure *domain.RefundFailureCode, at time.Time) domain.Refund {
	t.Helper()
	rf, err := domain.NewRefund(p, "alasan", uuid.New(), failure, at)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Tx.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		if _, err := r.Payments.LockByID(ctx, p.ID); err != nil {
			return err
		}
		if _, err := r.Merchants.LockByID(ctx, p.MerchantID); err != nil {
			return err
		}
		return r.Refunds.Insert(ctx, rf)
	})
	if err != nil {
		t.Fatal(err)
	}
	return rf
}

// RunRefundListContract. Data global: filter merchant per subtest; daftar admin (tanpa merchant)
// diuji lewat keyset yang dimulai dari refund milik subtest ini.
func RunRefundListContract(t *testing.T, factory func(t *testing.T) RefundListFixture) {
	ctx := context.Background()
	t.Run("terbaru dulu, filter merchant & status, keyset processed_at, konteks merchant & invoice", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		other, _ := f.Payment.SeedMerchant(t)
		base := time.Now().Add(-time.Hour)
		p1 := f.Payment.SeedPayment(t, m, base, time.Hour)
		p2 := f.Payment.SeedPayment(t, m, base, time.Hour)
		code := domain.RefundInsufficientMerchantBalance
		a := f.insertRefund(t, p1, &code, base.Add(time.Minute))
		b := f.insertRefund(t, p1, nil, base.Add(2*time.Minute))
		c := f.insertRefund(t, p2, &code, base.Add(3*time.Minute))
		f.insertRefund(t, f.Payment.SeedPayment(t, other, base, time.Hour), nil, base.Add(4*time.Minute))

		all, err := f.Refunds.ListRefunds(ctx, domain.RefundFilter{MerchantID: &m.ID, Limit: 10})
		if err != nil || len(all) != 3 || all[0].ID != c.ID || all[2].ID != a.ID {
			t.Fatalf("daftar merchant: %d %v", len(all), err)
		}
		if all[0].MerchantName != m.BusinessName || all[0].Status != domain.RefundFailed || all[0].FailureCode == nil ||
			all[1].Status != domain.RefundSucceeded || all[1].Reason == nil || *all[1].Reason != "alasan" ||
			!all[1].ProcessedAt.Equal(b.ProcessedAt) {
			t.Errorf("isi: %+v / %+v", all[0], all[1])
		}
		if p1.Description == nil && all[2].PaymentDescription != nil {
			t.Errorf("deskripsi invoice = %v", *all[2].PaymentDescription)
		}
		st := domain.RefundFailed
		failed, _ := f.Refunds.ListRefunds(ctx, domain.RefundFilter{MerchantID: &m.ID, Status: &st, Limit: 10})
		if len(failed) != 2 {
			t.Errorf("filter failed = %d", len(failed))
		}
		page2, _ := f.Refunds.ListRefunds(ctx, domain.RefundFilter{MerchantID: &m.ID, Limit: 10,
			After: &domain.Cursor{CreatedAt: all[0].ProcessedAt, ID: all[0].ID}})
		if len(page2) != 2 || page2[0].ID != b.ID {
			t.Errorf("keyset = %d", len(page2))
		}
		// Admin (tanpa merchant): refund merchant lain yang lebih baru ikut terlihat.
		global, _ := f.Refunds.ListRefunds(ctx, domain.RefundFilter{Limit: 100,
			After: &domain.Cursor{CreatedAt: base.Add(5 * time.Minute), ID: uuid.Max}})
		seen := map[uuid.UUID]bool{}
		for _, x := range global {
			seen[x.MerchantID] = true
		}
		if !seen[m.ID] || !seen[other.ID] {
			t.Errorf("daftar global tidak memuat kedua merchant: %v", seen)
		}
	})

	t.Run("deskripsi invoice: terisi dibaca apa adanya, kosong → nil", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		now := time.Now()
		withDesc, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
			MerchantID: m.ID, Amount: 1_000, Description: "Kopi susu ☕", CallbackURL: m.CallbackURL,
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Payment.Payments.Create(ctx, withDesc); err != nil {
			t.Fatal(err)
		}
		f.insertRefund(t, withDesc, nil, now.Add(time.Minute))
		f.insertRefund(t, f.Payment.SeedPayment(t, m, now, time.Hour), nil, now)

		got, err := f.Refunds.ListRefunds(ctx, domain.RefundFilter{MerchantID: &m.ID, Limit: 10})
		if err != nil || len(got) != 2 {
			t.Fatalf("daftar: %d %v", len(got), err)
		}
		if d := got[0].PaymentDescription; d == nil || *d != "Kopi susu ☕" {
			t.Errorf("deskripsi terisi = %v", d)
		}
		if d := got[1].PaymentDescription; d != nil {
			t.Errorf("deskripsi kosong = %q; want nil", *d)
		}
	})
}
