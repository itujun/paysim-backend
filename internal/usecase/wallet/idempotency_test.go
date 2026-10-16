package wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// Backstop di DB: Redis kehilangan state setelah COMMIT, retry datang dengan reference sama.
// Usecase dipanggil langsung (tanpa middleware) — persis yang terjadi bila key Redis hilang.

func TestTransfer_SameReferenceReturnsPriorResult(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(100_000_00), e.seed(0)
	in := TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 30_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
	first, err := e.svc.Transfer(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	// Transfer lain di antaranya: retry tetap mengembalikan balance_after ASLI, bukan saldo kini.
	if _, err := e.transfer(from, to, 1_000_00); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.Transfer(context.Background(), in)
	if err != nil || again != first {
		t.Fatalf("retry = %+v, err=%v; want identik %+v", again, err, first)
	}
	if got := e.balance(t, from); got != 69_000_00 {
		t.Errorf("saldo pengirim = %s; want 69000.00 (debit 30.000 sekali + 1.000)", got)
	}
	if n := len(e.ledger.EntriesOf(from.ID)); n != 2 {
		t.Errorf("entri ledger pengirim = %d; want 2", n)
	}
}

// Retry operasi yang sudah sukses tetap mendapat hasilnya walau kondisi sekarang akan menolak
// request baru (pengirim dinonaktifkan, saldo tidak cukup lagi).
func TestTransfer_SameReferenceBeatsCurrentRejections(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(30_000_00), e.seed(0)
	in := TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 30_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
	first, err := e.svc.Transfer(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	e.ledger.SetOwnerActive(from.UserID, false)
	if again, err := e.svc.Transfer(context.Background(), in); err != nil || again != first {
		t.Fatalf("retry setelah saldo habis & akun nonaktif = %+v, err=%v; want hasil pertama", again, err)
	}
}

func TestTransfer_SameReferenceDifferentPayloadRejected(t *testing.T) {
	for name, mutate := range map[string]func(in *TransferInput, other domain.Wallet){
		"nominal beda": func(in *TransferInput, _ domain.Wallet) { in.Amount = 31_000_00 },
		"tujuan beda":  func(in *TransferInput, other domain.Wallet) { in.ToWalletID = other.ID },
	} {
		t.Run(name, func(t *testing.T) {
			e := newTransferEnv()
			from, to, other := e.seed(100_000_00), e.seed(0), e.seed(0)
			in := TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 30_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
			if _, err := e.svc.Transfer(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			mutate(&in, other)
			if _, err := e.svc.Transfer(context.Background(), in); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
				t.Fatalf("err = %v; want ErrIdempotencyKeyReused", err)
			}
			if got := e.balance(t, from); got != 70_000_00 {
				t.Errorf("saldo pengirim = %s; want 70000.00 (tanpa debit kedua)", got)
			}
		})
	}
}

// Reference sama milik pengirim LAIN (UUIDv5 menyertakan user_id, jadi praktis mustahil) tidak
// boleh dianggap transfer milik pengirim ini.
func TestTransfer_ReferenceOfAnotherSenderNotReplayed(t *testing.T) {
	e := newTransferEnv()
	a, b, to := e.seed(100_000_00), e.seed(100_000_00), e.seed(0)
	ref := uuid.Must(uuid.NewV7())
	if _, err := e.svc.Transfer(context.Background(), TransferInput{FromUserID: a.UserID, ToWalletID: to.ID, Amount: 1_000_00, ReferenceID: ref}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Transfer(context.Background(), TransferInput{FromUserID: b.UserID, ToWalletID: to.ID, Amount: 1_000_00, ReferenceID: ref}); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(t, b); got != 99_000_00 {
		t.Errorf("saldo B = %s; want 99000.00 (transfer B diproses, bukan replay milik A)", got)
	}
}

func TestSimulateTopup_SameReferenceReturnsPriorTopup(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	in := SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
	first, err := e.svc.SimulateTopup(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if first.Topup.OrderID != domain.SimulatedOrderID(in.ReferenceID) {
		t.Errorf("order_id = %q; want %q (dari reference)", first.Topup.OrderID, domain.SimulatedOrderID(in.ReferenceID))
	}
	again, err := e.svc.SimulateTopup(context.Background(), in)
	if err != nil || again.Topup.ID != first.Topup.ID || again.ExpiresAt != first.ExpiresAt || again.Topup.Status != domain.TopupSuccess {
		t.Fatalf("retry = %+v, err=%v; want top-up yang sama %+v", again, err, first)
	}
	if got := e.balance(t, w); got != 50_000_00 || len(e.ledger.Topups().All()) != 1 || len(e.ledger.EntriesOf(w.ID)) != 1 {
		t.Errorf("saldo=%s topups=%d ledger=%d; want 50000.00 / 1 / 1", got, len(e.ledger.Topups().All()), len(e.ledger.EntriesOf(w.ID)))
	}

	in.Amount = 60_000_00
	if _, err := e.svc.SimulateTopup(context.Background(), in); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
		t.Fatalf("nominal beda: err = %v; want ErrIdempotencyKeyReused", err)
	}
	if got := e.balance(t, w); got != 50_000_00 {
		t.Errorf("saldo setelah payload beda = %s; want tetap 50000.00", got)
	}
}

func TestSimulateTopup_MissingReferenceIsInternal(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	_, err := e.svc.SimulateTopup(context.Background(), SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, errMissingReference) || len(e.ledger.Topups().All()) != 0 {
		t.Fatalf("err = %v; want errMissingReference tanpa menyentuh data", err)
	}
}
