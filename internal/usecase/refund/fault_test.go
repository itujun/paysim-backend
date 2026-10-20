package refund

import (
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory/faulttest"
)

// Gagal di setiap langkah tx refund → rollback total, tanpa sinyal dispatcher; retry dengan
// reference sama menghasilkan tepat satu refund.

func TestRefund_RollsBackAtEveryStep(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, w := e.paidInvoice(t, m, 25_000_50)
	before := e.notifier.n
	ref := uuid.Must(uuid.NewV7())

	// Payments.LockByID + Refunds.FindByReference + Wallets.GetByUserID + LockByIDs + Merchants.LockByID
	// + UpdateBalance ×2 + Insert ×2 + Payments.UpdateStatus + Refunds.Insert + Webhooks.Enqueue + COMMIT
	faulttest.Run(t, e.l, 13, func() error {
		_, err := e.refund(m, p, "rusak", ref)
		return err
	}, func() int { return e.notifier.n })

	if e.walletBalance(t, w) != 25_001_50 || e.l.MerchantBalance(m.ID) != 0 || e.status(t, p.ID) != domain.PaymentRefunded {
		t.Error("setelah sukses: saldo / status invoice tidak tepat sekali refund")
	}
	if len(e.l.RefundsOf(p.ID)) != 1 || len(e.events(domain.WebhookRefundSucceeded)) != 1 || e.notifier.n != before+1 {
		t.Error("setelah sukses: bukan tepat satu refund / webhook / sinyal")
	}
}

// Refund yang gagal saat eksekusi tetap TERCATAT (baris failed + webhook refund.failed) — catatan
// itu juga wajib ikut rollback bila tx gagal di tengah.
func TestRefund_FailedRecordRollsBackAtEveryStep(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, _ := e.paidInvoice(t, m, 10_000_00)
	e.l.SetMerchantBalance(m.ID, 9_999_99)
	ref := uuid.Must(uuid.NewV7())

	// Payments.LockByID + Refunds.FindByReference + Wallets.GetByUserID + LockByIDs + Merchants.LockByID
	// + Refunds.Insert + Webhooks.Enqueue + COMMIT
	faulttest.Run(t, e.l, 8, func() error {
		f, err := e.refund(m, p, "", ref)
		if err == nil && f.Status != domain.RefundFailed {
			t.Fatalf("refund = %+v; want failed", f)
		}
		return err
	}, func() int { return e.notifier.n })

	if len(e.l.RefundsOf(p.ID)) != 1 || len(e.events(domain.WebhookRefundFailed)) != 1 {
		t.Error("setelah sukses: bukan tepat satu refund failed + webhook refund.failed")
	}
}
