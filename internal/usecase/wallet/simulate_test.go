package wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestSimulateTopup_Success(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()

	res, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())})
	if err != nil {
		t.Fatal(err)
	}
	tp := res.Topup
	if tp.Source != domain.TopupSourceSimulated || tp.Status != domain.TopupSuccess || tp.SettledAt == nil ||
		!tp.SettledAt.Equal(fixedNow) || len(tp.OrderID) != 36 || tp.OrderID[:4] != "SIM-" {
		t.Errorf("hasil = %+v", tp)
	}
	if got := e.balance(t, w); got != 50_000_00 {
		t.Errorf("saldo = %s; want 50000.00", got)
	}
	entries := e.ledger.EntriesOf(w.ID)
	if len(entries) != 1 || entries[0].Type != domain.TransactionTopupSimulated || entries[0].Amount != 50_000_00 ||
		entries[0].BalanceAfter != 50_000_00 || entries[0].ReferenceID == nil || *entries[0].ReferenceID != tp.ID {
		t.Errorf("ledger = %+v; want 1 entri topup_simulated, reference_id = topups.id", entries)
	}
	stored := e.stored(t, tp)
	if stored.Status != domain.TopupSuccess || stored.Source != domain.TopupSourceSimulated || stored.SettledAt == nil {
		t.Errorf("tersimpan = %+v", stored)
	}
	if len(e.gateway.calls) != 0 {
		t.Error("simulasi memanggil gateway")
	}
}

func TestSimulateTopup_AmountValidation(t *testing.T) {
	for _, amount := range []domain.Money{0, -10_000_00, 10_000_50, 9_999_00, 10_000_001_00} {
		t.Run(amount.String(), func(t *testing.T) {
			e := newTopupEnv()
			w := e.seed()
			_, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: w.UserID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7())})
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != "amount" {
				t.Fatalf("err = %v; want ValidationError amount", err)
			}
			if len(e.ledger.Topups().All()) != 0 || e.balance(t, w) != 0 {
				t.Error("input tidak valid tetap menyentuh data")
			}
		})
	}
}

func TestSimulateTopup_InactiveOwner(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	e.ledger.SetOwnerActive(w.UserID, false)
	_, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())})
	if !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("err = %v; want ErrAccountInactive", err)
	}
	if n := len(e.ledger.Topups().All()); n != 0 || e.balance(t, w) != 0 {
		t.Errorf("topups=%d saldo=%s; akun nonaktif tidak boleh membuat baris topups", n, e.balance(t, w))
	}
}

// Overflow → rollback total: saldo, ledger, DAN baris topups (yang disisipkan di tx yang sama).
func TestSimulateTopup_OverflowRollsBack(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	start := domain.MaxMoney - 10_000_00
	if err := e.ledger.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		return r.Wallets.UpdateBalance(ctx, w.ID, start)
	}); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())})
	if !errors.Is(err, domain.ErrMoneyOverflow) {
		t.Fatalf("err = %v; want ErrMoneyOverflow", err)
	}
	if got := e.balance(t, w); got != start {
		t.Errorf("saldo = %s; want tetap %s", got, start)
	}
	if n := len(e.ledger.EntriesOf(w.ID)); n != 0 {
		t.Errorf("ledger = %d; want 0", n)
	}
	if n := len(e.ledger.Topups().All()); n != 0 {
		t.Errorf("baris topups = %d; want 0 (ikut rollback)", n)
	}
}

func TestSimulateTopup_MissingWalletIsInternal(t *testing.T) {
	e := newTopupEnv()
	_, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: uuid.Must(uuid.NewV7()), Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())})
	if !errors.Is(err, ErrWalletMissing) {
		t.Fatalf("err = %v; want ErrWalletMissing", err)
	}
}
