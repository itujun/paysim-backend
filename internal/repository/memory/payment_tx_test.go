package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// seedInvoice: merchant + invoice pending + wallet di satu Ledger.
func seedInvoice(t *testing.T) (*Ledger, domain.Merchant, domain.PaymentRequest, domain.Wallet) {
	t.Helper()
	l := NewLedger()
	m := domain.Merchant{ID: uuid.Must(uuid.NewV7()), UserID: uuid.Must(uuid.NewV7()), CallbackURL: "https://x.test"}
	l.addMerchant(m)
	p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{MerchantID: m.ID, Amount: 100, CallbackURL: m.CallbackURL}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.PaymentRequests().Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return l, m, p, l.AddWallet(uuid.Must(uuid.NewV7()), 1_000)
}

// Guard urutan lock jalur invoice (payment_requests → wallets → merchants): di Postgres urutan
// berlawanan antar tx berpotensi deadlock; mutex global memory tidak pernah deadlock, jadi hanya
// guard ini yang menangkapnya.
func TestTxScope_InvoiceLockOrder(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(r domain.Repos, m domain.Merchant, p domain.PaymentRequest, w domain.Wallet) error{
		"wallet lalu invoice": func(r domain.Repos, _ domain.Merchant, p domain.PaymentRequest, w domain.Wallet) error {
			if _, err := r.Wallets.LockByIDs(ctx, w.ID); err != nil {
				return err
			}
			_, err := r.Payments.LockByID(ctx, p.ID)
			return err
		},
		"merchant lalu wallet": func(r domain.Repos, m domain.Merchant, _ domain.PaymentRequest, w domain.Wallet) error {
			if _, err := r.Merchants.LockByID(ctx, m.ID); err != nil {
				return err
			}
			_, err := r.Wallets.LockByIDs(ctx, w.ID)
			return err
		},
		"merchant lalu invoice": func(r domain.Repos, m domain.Merchant, p domain.PaymentRequest, _ domain.Wallet) error {
			if _, err := r.Merchants.LockByID(ctx, m.ID); err != nil {
				return err
			}
			_, err := r.Payments.LockByID(ctx, p.ID)
			return err
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			l, m, p, w := seedInvoice(t)
			err := l.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error { return fn(r, m, p, w) })
			if !errors.Is(err, errLockOrder) {
				t.Fatalf("err = %v; want errLockOrder", err)
			}
		})
	}
	t.Run("urutan kanonik diterima", func(t *testing.T) {
		l, m, p, w := seedInvoice(t)
		err := l.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			if _, err := r.Payments.LockByID(ctx, p.ID); err != nil {
				return err
			}
			if _, err := r.Wallets.LockByIDs(ctx, w.ID); err != nil {
				return err
			}
			_, err := r.Merchants.LockByID(ctx, m.ID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

// Guard "kunci induk sebelum INSERT anak ber-FK": entri merchant / entri ber-invoice tanpa lock
// induknya di tx yang sama ditolak (pola deadlock KEY SHARE → upgrade lock di Postgres).
func TestTxScope_EntryRequiresLockedParents(t *testing.T) {
	ctx := context.Background()
	l, m, p, w := seedInvoice(t)
	ref := domain.EntryRef{PaymentRequestID: new(p.ID)}
	merchantEntry, err := domain.NewMerchantEntry(m, domain.TransactionPaymentIn, 100, ref)
	if err != nil {
		t.Fatal(err)
	}
	walletEntry, err := domain.NewWalletEntry(w, domain.TransactionPaymentOut, 100, ref)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		lock  func(r domain.Repos) error
		entry domain.Transaction
	}{
		"entri merchant tanpa lock merchant": {func(r domain.Repos) error {
			_, err := r.Payments.LockByID(ctx, p.ID)
			return err
		}, merchantEntry},
		"entri ber-invoice tanpa lock invoice": {func(r domain.Repos) error {
			_, err := r.Wallets.LockByIDs(ctx, w.ID)
			return err
		}, walletEntry},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := l.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
				if err := tc.lock(r); err != nil {
					return err
				}
				return r.Transactions.Insert(ctx, tc.entry)
			})
			if !errors.Is(err, errParentNotLocked) {
				t.Fatalf("err = %v; want errParentNotLocked", err)
			}
		})
	}
}

func TestWebhookEnqueue_RequiresLockedMerchant(t *testing.T) {
	l, m, _, _ := seedInvoice(t)
	w, err := domain.NewWebhookLog(m.ID, nil, domain.WebhookPaymentSucceeded, "https://x.test", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	err = l.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error { return r.Webhooks.Enqueue(ctx, w) })
	if !errors.Is(err, errParentNotLocked) {
		t.Fatalf("err = %v; want errParentNotLocked", err)
	}
}

// Lapis terakhir "refund penuh sekali" (cermin uq_refunds_succeeded): refund sukses kedua untuk
// invoice yang sama ditolak walau usecase lupa memeriksa status; refund gagal boleh berulang.
func TestRefundInsert_AtMostOneSucceededPerInvoice(t *testing.T) {
	l, m, p, _ := seedInvoice(t)
	insert := func(failure *domain.RefundFailureCode) error {
		return l.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
			if _, err := r.Payments.LockByID(ctx, p.ID); err != nil {
				return err
			}
			if _, err := r.Merchants.LockByID(ctx, m.ID); err != nil {
				return err
			}
			f, err := domain.NewRefund(p, "", uuid.Must(uuid.NewV7()), failure, time.Now())
			if err != nil {
				return err
			}
			return r.Refunds.Insert(ctx, f)
		})
	}
	code := domain.RefundInsufficientMerchantBalance
	for range 2 {
		if err := insert(&code); err != nil {
			t.Fatalf("refund gagal berulang ditolak: %v", err)
		}
	}
	if err := insert(nil); err != nil {
		t.Fatal(err)
	}
	if err := insert(nil); !errors.Is(err, errRefundUnique) {
		t.Fatalf("refund sukses kedua: err = %v; want errRefundUnique", err)
	}
}
