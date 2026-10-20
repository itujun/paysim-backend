package payment

import (
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory/faulttest"
)

// Gagal di setiap langkah tx checkout → rollback total (saldo, ledger, status invoice, outbox),
// dispatcher webhook tidak dibangunkan, retry dengan reference sama membayar tepat sekali.
func TestCheckout_RollsBackAtEveryStep(t *testing.T) {
	e := newEnv(t, Config{})
	n := &countNotifier{}
	e.svc.notifier = n
	m, p := e.invoice(t, 15_000_25)
	w := e.payer(20_000_00)
	ref := uuid.Must(uuid.NewV7())

	// Payments.LockByID + Wallets.LockByIDs + Merchants.LockByID + UpdateBalance ×2 + Insert ×2
	// + Payments.UpdateStatus + Webhooks.Enqueue + COMMIT
	faulttest.Run(t, e.ledger, 10, func() error {
		_, err := e.pay(w, p, ref)
		return err
	}, func() int { return n.n })

	if e.walletBalance(t, w) != 4_999_75 || e.ledger.MerchantBalance(m.ID) != 15_000_25 || e.status(t, p.ID) != domain.PaymentPaid {
		t.Error("setelah sukses: saldo / status invoice tidak tepat sekali bayar")
	}
	if n.n != 1 {
		t.Errorf("Notify %d kali; want 1 (hanya tx yang COMMIT)", n.n)
	}
}
