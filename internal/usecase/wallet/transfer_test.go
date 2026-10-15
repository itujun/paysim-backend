package wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

type transferEnv struct {
	ledger *memory.Ledger
	tx     *spyTx
	svc    *Service
}

func newTransferEnv() *transferEnv {
	l := memory.NewLedger()
	tx := &spyTx{inner: l}
	return &transferEnv{ledger: l, tx: tx, svc: NewService(Deps{Wallets: l, Tx: tx})}
}

func (e *transferEnv) seed(balance domain.Money) domain.Wallet {
	return e.ledger.AddWallet(uuid.Must(uuid.NewV7()), balance)
}

func (e *transferEnv) balance(t *testing.T, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := e.ledger.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func (e *transferEnv) transfer(from, to domain.Wallet, amount domain.Money) (TransferResult, error) {
	return e.svc.Transfer(context.Background(), TransferInput{
		FromUserID: from.UserID, ToWalletID: to.ID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7()),
	})
}

// assertUntouched: saldo tetap & tidak ada satu pun entri ledger (rollback total).
func (e *transferEnv) assertUntouched(t *testing.T, ws ...domain.Wallet) {
	t.Helper()
	for _, w := range ws {
		if got := e.balance(t, w); got != w.Balance {
			t.Errorf("saldo wallet %s = %s; want tetap %s", w.ID, got, w.Balance)
		}
		if n := len(e.ledger.EntriesOf(w.ID)); n != 0 {
			t.Errorf("wallet %s punya %d entri ledger; want 0", w.ID, n)
		}
	}
}

// spyTx meneruskan ke Ledger, mencatat jumlah tx, dan bisa menggagalkan Insert ke-N.
type spyTx struct {
	inner      domain.TxManager
	calls      int
	failInsert int // 0 = tidak pernah gagal
}

var errInjected = errors.New("insert gagal (injeksi test)")

func (s *spyTx) WithinTx(ctx context.Context, fn func(context.Context, domain.Repos) error) error {
	s.calls++
	return s.inner.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		r.Transactions = &failingInserts{TransactionRepository: r.Transactions, failAt: s.failInsert}
		return fn(ctx, r)
	})
}

type failingInserts struct {
	domain.TransactionRepository
	n, failAt int
}

func (f *failingInserts) Insert(ctx context.Context, t domain.Transaction) error {
	if f.n++; f.n == f.failAt {
		return errInjected
	}
	return f.TransactionRepository.Insert(ctx, t)
}

func TestTransfer_Success(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(100_000_00), e.seed(5_00)
	ref := uuid.Must(uuid.NewV7())

	res, err := e.svc.Transfer(context.Background(), TransferInput{
		FromUserID: from.UserID, ToWalletID: to.ID, Amount: 25_000_50, ReferenceID: ref,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := TransferResult{ReferenceID: ref, FromWalletID: from.ID, ToWalletID: to.ID, Amount: 25_000_50, BalanceAfter: 74_999_50}
	if res != want {
		t.Errorf("result = %+v; want %+v", res, want)
	}
	if got := e.balance(t, from); got != 74_999_50 {
		t.Errorf("saldo pengirim = %s; want 74999.50", got)
	}
	if got := e.balance(t, to); got != 25_005_50 {
		t.Errorf("saldo penerima = %s; want 25005.50", got)
	}

	// Satu entri per sisi, tipe & arah benar, reference_id SAMA (dari input), balance_after = saldo akhir.
	for _, c := range []struct {
		w       domain.Wallet
		typ     domain.TransactionType
		balance domain.Money
	}{{from, domain.TransactionTransferOut, 74_999_50}, {to, domain.TransactionTransferIn, 25_005_50}} {
		es := e.ledger.EntriesOf(c.w.ID)
		if len(es) != 1 {
			t.Fatalf("wallet %s: %d entri; want 1", c.w.ID, len(es))
		}
		got := es[0]
		if got.Type != c.typ || got.Amount != 25_000_50 || got.BalanceAfter != c.balance ||
			got.ReferenceID == nil || *got.ReferenceID != ref || got.MerchantID != nil {
			t.Errorf("entri %s = %+v; want type %s amount 25000.50 balance_after %s ref %s", c.w.ID, got, c.typ, c.balance, ref)
		}
	}
}

// Dua urutan ID (pengirim < penerima dan sebaliknya) sama-sama sukses. Ledger memory menolak
// lock di luar urutan kanonik, jadi usecase yang mengunci satu per satu (pengirim dulu) gagal di sini.
func TestTransfer_BothIDOrders(t *testing.T) {
	e := newTransferEnv()
	a, b := e.seed(10_00), e.seed(10_00)
	if _, err := e.transfer(a, b, 3_00); err != nil {
		t.Fatalf("a→b: %v", err)
	}
	if _, err := e.transfer(b, a, 1_00); err != nil {
		t.Fatalf("b→a: %v", err)
	}
	if ga, gb := e.balance(t, a), e.balance(t, b); ga != 8_00 || gb != 12_00 {
		t.Errorf("saldo a=%s b=%s; want 8.00 12.00", ga, gb)
	}
}

func TestTransfer_ExactBalanceToZero(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(7_77), e.seed(0)
	res, err := e.transfer(from, to, 7_77)
	if err != nil || res.BalanceAfter != 0 || e.balance(t, to) != 7_77 {
		t.Fatalf("res=%+v err=%v saldo penerima=%s", res, err, e.balance(t, to))
	}
}

func TestTransfer_InsufficientBalanceRollsBack(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(10_00), e.seed(0)
	if _, err := e.transfer(from, to, 10_01); !errors.Is(err, domain.ErrInsufficientBalance) {
		t.Fatalf("err = %v; want ErrInsufficientBalance", err)
	}
	e.assertUntouched(t, from, to)
}

func TestTransfer_InvalidInputRejectedBeforeTx(t *testing.T) {
	cases := []struct {
		name  string
		amt   domain.Money
		to    func(domain.Wallet) uuid.UUID
		field string
	}{
		{"amount nol", 0, func(w domain.Wallet) uuid.UUID { return w.ID }, "amount"},
		{"amount negatif", -5_00, func(w domain.Wallet) uuid.UUID { return w.ID }, "amount"},
		{"tujuan kosong", 1_00, func(domain.Wallet) uuid.UUID { return uuid.Nil }, "to_wallet_id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newTransferEnv()
			from, to := e.seed(10_00), e.seed(0)
			_, err := e.svc.Transfer(context.Background(), TransferInput{
				FromUserID: from.UserID, ToWalletID: c.to(to), Amount: c.amt, ReferenceID: uuid.Must(uuid.NewV7()),
			})
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != c.field {
				t.Fatalf("err = %v; want ValidationError field %q", err, c.field)
			}
			if e.tx.calls != 0 {
				t.Errorf("transaksi dibuka %d kali; want 0", e.tx.calls)
			}
			e.assertUntouched(t, from, to)
		})
	}
}

// reference_id kosong = bug pemanggil (bukan input klien) → bukan ValidationError (tidak jadi 400).
func TestTransfer_MissingReferenceIsInternal(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(10_00), e.seed(0)
	_, err := e.svc.Transfer(context.Background(), TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 1_00})
	if !errors.Is(err, errMissingReference) || errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v; want errMissingReference (bukan validasi)", err)
	}
	e.assertUntouched(t, from, to)
}

func TestTransfer_SelfTransferRejectedBeforeLock(t *testing.T) {
	e := newTransferEnv()
	w := e.seed(10_00)
	if _, err := e.transfer(w, w, 1_00); !errors.Is(err, ErrSelfTransfer) {
		t.Fatalf("err = %v; want ErrSelfTransfer", err)
	}
	if e.tx.calls != 0 {
		t.Errorf("transaksi dibuka %d kali; want 0 (ditolak sebelum lock)", e.tx.calls)
	}
	e.assertUntouched(t, w)
}

// Tujuan tidak ada dan tujuan nonaktif HARUS tak bisa dibedakan dari luar (anti-enumerasi):
// sentinel & pesan error identik, dan saldo pengirim tidak tersentuh.
func TestTransfer_MissingAndInactiveRecipientIdentical(t *testing.T) {
	e := newTransferEnv()
	from, inactive := e.seed(10_00), e.seed(0)
	e.ledger.SetOwnerActive(inactive.UserID, false)

	_, errMissing := e.svc.Transfer(context.Background(), TransferInput{
		FromUserID: from.UserID, ToWalletID: uuid.Must(uuid.NewV7()), Amount: 1_00, ReferenceID: uuid.Must(uuid.NewV7()),
	})
	_, errInactive := e.transfer(from, inactive, 1_00)

	for name, err := range map[string]error{"tidak ada": errMissing, "nonaktif": errInactive} {
		if !errors.Is(err, ErrRecipientNotFound) {
			t.Errorf("%s: err = %v; want ErrRecipientNotFound", name, err)
		}
	}
	if errMissing == nil || errInactive == nil || errMissing.Error() != errInactive.Error() {
		t.Errorf("pesan berbeda: %v vs %v", errMissing, errInactive)
	}
	e.assertUntouched(t, from, inactive)
}

// Auth middleware stateless: token pengirim masih sah setelah akun dinonaktifkan, jadi usecase
// yang menolak — dicek SEBELUM status penerima agar pengirim nonaktif tidak bisa mengintip apa pun.
func TestTransfer_InactiveSenderRejected(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(10_00), e.seed(0)
	e.ledger.SetOwnerActive(from.UserID, false)
	e.ledger.SetOwnerActive(to.UserID, false)
	if _, err := e.transfer(from, to, 1_00); !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("err = %v; want ErrAccountInactive", err)
	}
	from.OwnerActive, to.OwnerActive = false, false
	e.assertUntouched(t, from, to)
}

func TestTransfer_SenderWithoutWalletIsInternal(t *testing.T) {
	e := newTransferEnv()
	to := e.seed(0)
	_, err := e.svc.Transfer(context.Background(), TransferInput{
		FromUserID: uuid.Must(uuid.NewV7()), ToWalletID: to.ID, Amount: 1_00, ReferenceID: uuid.Must(uuid.NewV7()),
	})
	if !errors.Is(err, ErrWalletMissing) || errors.Is(err, ErrRecipientNotFound) {
		t.Fatalf("err = %v; want ErrWalletMissing", err)
	}
}

// Saldo penerima melewati MaxMoney → seluruh transfer batal, pengirim tidak terdebit.
func TestTransfer_RecipientOverflowRollsBack(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(10_00), e.seed(domain.MaxMoney-1)
	if _, err := e.transfer(from, to, 2); !errors.Is(err, domain.ErrMoneyOverflow) {
		t.Fatalf("err = %v; want ErrMoneyOverflow", err)
	}
	e.assertUntouched(t, from, to)

	if _, err := e.transfer(from, to, 1); err != nil { // tepat di batas masih sah
		t.Fatalf("transfer tepat ke MaxMoney: %v", err)
	}
	if got := e.balance(t, to); got != domain.MaxMoney {
		t.Errorf("saldo penerima = %s; want MaxMoney", got)
	}
}

// Insert ledger kedua (transfer_in) gagal → debit, credit, dan entri pertama ikut batal.
func TestTransfer_LedgerFailureRollsBackEverything(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		e := newTransferEnv()
		e.tx.failInsert = failAt
		from, to := e.seed(10_00), e.seed(0)
		if _, err := e.transfer(from, to, 1_00); !errors.Is(err, errInjected) {
			t.Fatalf("failAt=%d: err = %v; want errInjected", failAt, err)
		}
		e.assertUntouched(t, from, to)
	}
}

func TestTransfer_ContextCanceled(t *testing.T) {
	e := newTransferEnv()
	from, to := e.seed(10_00), e.seed(0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.svc.Transfer(ctx, TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 1_00, ReferenceID: uuid.Must(uuid.NewV7())})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
	e.assertUntouched(t, from, to)
}
