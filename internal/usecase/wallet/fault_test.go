package wallet

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory/faulttest"
)

// Gagal di setiap langkah tx → rollback total, error diteruskan, retry dengan reference sama sukses.

func TestTransfer_RollsBackAtEveryStep(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(100_000_00), e.seed(5_00)
	in := TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 25_000_50, ReferenceID: uuid.Must(uuid.NewV7())}

	// FindByReference ×1 + LockByIDs + UpdateBalance ×2 + Insert ×2 + COMMIT
	faulttest.Run(t, e.ledger, 7, func() error {
		_, err := e.svc.Transfer(context.Background(), in)
		return err
	}, noSideEffects)

	if got := e.balance(t, from); got != 74_999_50 {
		t.Errorf("saldo pengirim setelah sukses = %s; want 74999.50 (didebit sekali)", got)
	}
}

func TestSimulateTopup_RollsBackAtEveryStep(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	in := SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())}

	// LockByIDs + LockByOrderID + Create + LockByIDs (credit) + UpdateBalance + Insert + UpdateStatus + COMMIT
	faulttest.Run(t, e.ledger, 8, func() error {
		_, err := e.svc.SimulateTopup(context.Background(), in)
		return err
	}, func() int { return len(e.gateway.calls) })

	if got := e.balance(t, w); got != 50_000_00 {
		t.Errorf("saldo setelah sukses = %s; want 50000.00 (dikredit sekali)", got)
	}
}

func TestHandleTopupNotification_SettlementRollsBackAtEveryStep(t *testing.T) {
	e := newTopupEnv()
	w, tp := e.seedPending(t, 50_000_00)

	// LockByOrderID + LockByIDs + UpdateBalance + Insert + UpdateStatus + COMMIT
	faulttest.Run(t, e.ledger, 6, func() error {
		return e.notify(tp, domain.TopupSuccess, "settlement")
	}, noSideEffects)

	e.assertCreditedOnce(t, w, tp, 0)
}

func noSideEffects() int { return 0 }
