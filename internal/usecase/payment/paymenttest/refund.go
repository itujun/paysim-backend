package paymenttest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/payment"
	"github.com/itujun/paysim-backend/internal/usecase/refund"
)

func newRefundService(f Fixture) *refund.Service {
	return refund.NewService(refund.Deps{Merchants: f.Payment.Merchants, Tx: f.Wallet.Tx})
}

// paid: invoice Rp amount milik m, dibayar wallet baru bersaldo tepat amount (saldo 0 setelahnya).
func paid(t *testing.T, f Fixture, m domain.Merchant, amount domain.Money) (domain.PaymentRequest, domain.Wallet) {
	t.Helper()
	p := invoice(t, f, m, amount)
	w := f.Wallet.SeedWallet(t, amount)
	if _, err := newService(f).Checkout(context.Background(), payment.CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	return p, w
}

// RunRefundSuite: kontensi maksimal pada refund — invoice, merchant, dan campuran dengan checkout.
func RunRefundSuite(t *testing.T, factory func(t *testing.T) Fixture) {
	const n = 20
	ctx := context.Background()

	t.Run("20 refund serentak satu invoice (key berbeda) → tepat satu sukses, uang kembali sekali", func(t *testing.T) {
		f := factory(t)
		svc := newRefundService(f)
		m, _ := f.Payment.SeedMerchant(t)
		p, w := paid(t, f, m, 30_000_00)
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, _ int) error {
			r, err := svc.Create(ctx, refund.CreateInput{MerchantUserID: m.UserID, PaymentID: p.ID, ReferenceID: uuid.New()})
			if err == nil && r.Status != domain.RefundSucceeded {
				return errors.New("refund tercatat " + string(r.Status))
			}
			return err
		})
		ok := 0
		for i, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, domain.ErrPaymentAlreadyRefunded):
				t.Errorf("refund %d: %v", i, err)
			}
		}
		if ok != 1 {
			t.Fatalf("%d refund sukses; want 1", ok)
		}
		if got := walletBalance(t, f, w); got != 30_000_00 {
			t.Errorf("saldo pembayar %s; want 30000.00 (dikembalikan sekali)", got)
		}
		if got := merchantBalance(t, f, m); got != 0 {
			t.Errorf("saldo merchant %s; want 0", got)
		}
		if c := countTypes(f.EntriesOfPayment(t, p.ID)); c[domain.TransactionRefundIn] != 1 || c[domain.TransactionRefundOut] != 1 {
			t.Errorf("entri refund = %v", c)
		}
	})

	t.Run("20 retry serentak key sama → satu refund, hasil identik", func(t *testing.T) {
		f := factory(t)
		svc := newRefundService(f)
		m, _ := f.Payment.SeedMerchant(t)
		p, w := paid(t, f, m, 7_777_77)
		ref := uuid.New()
		results := make([]domain.Refund, n)
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			var err error
			results[i], err = svc.Create(ctx, refund.CreateInput{MerchantUserID: m.UserID, PaymentID: p.ID, ReferenceID: ref})
			return err
		})
		for i, err := range errs {
			if err != nil || results[i].ID != results[0].ID || results[i].Status != domain.RefundSucceeded {
				t.Fatalf("retry %d: %+v %v", i, results[i], err)
			}
		}
		if got := walletBalance(t, f, w); got != 7_777_77 {
			t.Errorf("saldo %s; want dikredit sekali", got)
		}
	})

	t.Run("20 invoice satu merchant di-refund serentak → saldo merchant 0, ledger merchant serial", func(t *testing.T) {
		f := factory(t)
		svc := newRefundService(f)
		m, _ := f.Payment.SeedMerchant(t)
		invoices, payers := make([]domain.PaymentRequest, n), make([]domain.Wallet, n)
		for i := range n {
			invoices[i], payers[i] = paid(t, f, m, domain.Money(1_000_00+i*3_03))
		}
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			_, err := svc.Create(ctx, refund.CreateInput{MerchantUserID: m.UserID, PaymentID: invoices[i].ID, ReferenceID: uuid.New()})
			return err
		})
		if slices.ContainsFunc(errs, func(err error) bool { return err != nil }) {
			t.Fatalf("errors: %v", errs)
		}
		if got := merchantBalance(t, f, m); got != 0 {
			t.Fatalf("saldo merchant %s; want 0 (debit hilang = lock merchant tidak bekerja)", got)
		}
		for i, w := range payers {
			if got := walletBalance(t, f, w); got != invoices[i].Amount {
				t.Errorf("payer %d saldo %s; want %s", i, got, invoices[i].Amount)
			}
		}
		repotest.AssertLedgerChain(t, f.MerchantLedger(t, m.ID), 0)
	})

	t.Run("refund ∥ checkout pada merchant & pembayar yang sama → tanpa deadlock, total uang tetap", func(t *testing.T) {
		f := factory(t)
		svc, pay := newRefundService(f), newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		w := f.Wallet.SeedWallet(t, 0)
		var toRefund, toPay []domain.PaymentRequest
		for range n / 2 { // invoice yang sudah dibayar w (saldo w tetap 0 setelah seed+bayar)
			p := invoice(t, f, m, 1_000_00)
			topup(t, f, w, 1_000_00)
			if _, err := pay.Checkout(ctx, payment.CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: uuid.New()}); err != nil {
				t.Fatal(err)
			}
			toRefund = append(toRefund, p)
			toPay = append(toPay, invoice(t, f, m, 500_00))
		}
		topup(t, f, w, domain.Money(n/2)*500_00)
		before := walletBalance(t, f, w) + merchantBalance(t, f, m)
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			if i%2 == 0 {
				_, err := svc.Create(ctx, refund.CreateInput{MerchantUserID: m.UserID, PaymentID: toRefund[i/2].ID, ReferenceID: uuid.New()})
				return err
			}
			_, err := pay.Checkout(ctx, payment.CheckoutInput{UserID: w.UserID, PaymentID: toPay[i/2].ID, ReferenceID: uuid.New()})
			return err
		})
		if slices.ContainsFunc(errs, func(err error) bool { return err != nil }) {
			t.Fatalf("errors: %v", errs)
		}
		if after := walletBalance(t, f, w) + merchantBalance(t, f, m); after != before {
			t.Fatalf("total uang %s → %s", before, after)
		}
		if got := merchantBalance(t, f, m); got != domain.Money(n/2)*500_00 {
			t.Errorf("merchant %s; want hanya pembayaran baru", got)
		}
		repotest.AssertLedgerChain(t, f.Wallet.LedgerOf(t, w.ID), 0)
	})
}

// topup: tambah saldo wallet lewat jalur tx (setara seed), bukan lewat usecase yang diuji.
func topup(t *testing.T, f Fixture, w domain.Wallet, amount domain.Money) {
	t.Helper()
	err := f.Wallet.Tx.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		ws, err := r.Wallets.LockByIDs(ctx, w.ID)
		if err != nil {
			return err
		}
		x := ws[0]
		if err := x.Credit(amount); err != nil {
			return err
		}
		if err := r.Wallets.UpdateBalance(ctx, x.ID, x.Balance); err != nil {
			return err
		}
		e, err := domain.NewWalletEntry(x, domain.TransactionTopupSimulated, amount, domain.EntryRef{ReferenceID: new(uuid.New())})
		if err != nil {
			return err
		}
		return r.Transactions.Insert(ctx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
}
