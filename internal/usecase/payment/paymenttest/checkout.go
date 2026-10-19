// Package paymenttest berisi suite checkout yang dijalankan ke memory DAN Postgres — fixture
// sama, skenario sama. Yang hanya terbukti di Postgres (row lock invoice & merchant) ikut teruji
// begitu fixture Postgres dipasang.
package paymenttest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/payment"
)

// Fixture: repository wallet + payment dari satu implementasi.
type Fixture struct {
	Wallet  repotest.WalletFixture
	Payment repotest.PaymentFixture
	// MerchantLedger: entri ledger merchant urut created_at, id.
	MerchantLedger func(t *testing.T, merchantID uuid.UUID) []domain.Transaction
	// EntriesOfPayment: entri ledger milik invoice.
	EntriesOfPayment func(t *testing.T, paymentID uuid.UUID) []domain.Transaction
}

func newService(f Fixture) *payment.Service {
	return payment.NewService(payment.Deps{
		Merchants: f.Payment.Merchants, Payments: f.Payment.Payments, Wallets: f.Wallet.Wallets, Tx: f.Wallet.Tx,
	}, payment.Config{})
}

func merchantBalance(t *testing.T, f Fixture, m domain.Merchant) domain.Money {
	t.Helper()
	got, err := f.Payment.Merchants.GetByID(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func walletBalance(t *testing.T, f Fixture, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := f.Wallet.Wallets.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func invoice(t *testing.T, f Fixture, m domain.Merchant, amount domain.Money) domain.PaymentRequest {
	t.Helper()
	p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
		MerchantID: m.ID, Amount: amount, CallbackURL: m.CallbackURL, TTL: time.Hour,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Payment.Payments.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func countTypes(entries []domain.Transaction) map[domain.TransactionType]int {
	out := map[domain.TransactionType]int{}
	for _, e := range entries {
		out[e.Type]++
	}
	return out
}

// RunCheckoutSuite: kontensi maksimal (barrier) pada satu invoice, satu pembayar, satu merchant.
func RunCheckoutSuite(t *testing.T, factory func(t *testing.T) Fixture) {
	const n = 20

	t.Run("20 user membayar invoice yang sama → tepat satu sukses, merchant dikredit sekali", func(t *testing.T) {
		f := factory(t)
		svc := newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		p := invoice(t, f, m, 30_000_00)
		payers := make([]domain.Wallet, n)
		for i := range payers {
			payers[i] = f.Wallet.SeedWallet(t, 100_000_00)
		}
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			_, err := svc.Checkout(ctx, payment.CheckoutInput{UserID: payers[i].UserID, PaymentID: p.ID, ReferenceID: uuid.New()})
			return err
		})
		var winners []int
		for i, err := range errs {
			switch {
			case err == nil:
				winners = append(winners, i)
			case !errors.Is(err, domain.ErrPaymentAlreadyPaid):
				t.Errorf("payer %d: %v; want sukses atau ErrPaymentAlreadyPaid", i, err)
			}
		}
		if len(winners) != 1 {
			t.Fatalf("%d pembayaran sukses; want tepat 1", len(winners))
		}
		for i, w := range payers {
			want := domain.Money(100_000_00)
			if i == winners[0] {
				want = 70_000_00
			}
			if got := walletBalance(t, f, w); got != want {
				t.Errorf("payer %d saldo %s; want %s", i, got, want)
			}
		}
		if got := merchantBalance(t, f, m); got != 30_000_00 {
			t.Errorf("merchant %s; want dikredit sekali 30000.00", got)
		}
		if c := countTypes(f.EntriesOfPayment(t, p.ID)); c[domain.TransactionPaymentOut] != 1 || c[domain.TransactionPaymentIn] != 1 || len(c) != 2 {
			t.Errorf("entri ledger invoice = %v; want satu payment_out + satu payment_in", c)
		}
	})

	t.Run("20 retry user yang sama (key berbeda) → didebit sekali, semua hasil identik", func(t *testing.T) {
		f := factory(t)
		svc := newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		p := invoice(t, f, m, 12_345_67)
		w := f.Wallet.SeedWallet(t, 50_000_00)
		results := make([]payment.CheckoutResult, n)
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			var err error
			results[i], err = svc.Checkout(ctx, payment.CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: uuid.New()})
			return err
		})
		for i, err := range errs {
			if err != nil {
				t.Fatalf("retry %d: %v", i, err)
			}
			r, first := results[i], results[0]
			if r.ReferenceID != first.ReferenceID || r.BalanceAfter != first.BalanceAfter || !r.Payment.PaidAt.Equal(*first.Payment.PaidAt) {
				t.Errorf("hasil %d berbeda: %+v vs %+v", i, r, first)
			}
		}
		if got := walletBalance(t, f, w); got != 37_654_33 {
			t.Errorf("saldo %s; want 37654.33 (sekali debit)", got)
		}
		if got := merchantBalance(t, f, m); got != 12_345_67 {
			t.Errorf("merchant %s", got)
		}
	})

	t.Run("20 invoice satu merchant dibayar serentak → saldo merchant tepat, ledger serial", func(t *testing.T) {
		f := factory(t)
		svc := newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		invoices, payers := make([]domain.PaymentRequest, n), make([]domain.Wallet, n)
		var sum domain.Money
		for i := range n {
			amount := domain.Money(1_000_00 + i*1_01)
			invoices[i], payers[i] = invoice(t, f, m, amount), f.Wallet.SeedWallet(t, amount)
			sum += amount
		}
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			_, err := svc.Checkout(ctx, payment.CheckoutInput{UserID: payers[i].UserID, PaymentID: invoices[i].ID, ReferenceID: uuid.New()})
			return err
		})
		for i, err := range errs {
			if err != nil {
				t.Errorf("checkout %d: %v", i, err)
			}
			if got := walletBalance(t, f, payers[i]); got != 0 {
				t.Errorf("payer %d saldo %s; want 0", i, got)
			}
		}
		if got := merchantBalance(t, f, m); got != sum {
			t.Fatalf("merchant %s; want %s (credit hilang = lock merchant tidak bekerja)", got, sum)
		}
		entries := f.MerchantLedger(t, m.ID)
		if len(entries) != n {
			t.Fatalf("%d entri merchant; want %d", len(entries), n)
		}
		repotest.AssertLedgerChain(t, entries, 0)
	})

	t.Run("satu wallet membayar 20 invoice serentak dengan saldo untuk 7 → 7 sukses, sisanya saldo kurang", func(t *testing.T) {
		f := factory(t)
		svc := newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		w := f.Wallet.SeedWallet(t, 70_000_00+5_00)
		invoices := make([]domain.PaymentRequest, n)
		for i := range invoices {
			invoices[i] = invoice(t, f, m, 10_000_00)
		}
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			_, err := svc.Checkout(ctx, payment.CheckoutInput{UserID: w.UserID, PaymentID: invoices[i].ID, ReferenceID: uuid.New()})
			return err
		})
		ok := 0
		for i, err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, domain.ErrInsufficientBalance):
				t.Errorf("checkout %d: %v", i, err)
			}
		}
		if ok != 7 {
			t.Fatalf("%d sukses; want 7", ok)
		}
		if got := walletBalance(t, f, w); got != 5_00 {
			t.Errorf("saldo %s; want 5.00", got)
		}
		if got := merchantBalance(t, f, m); got != 70_000_00 {
			t.Errorf("merchant %s; want 70000.00", got)
		}
		repotest.AssertLedgerChain(t, f.Wallet.LedgerOf(t, w.ID), 70_000_00+5_00)
		// Invoice yang gagal tetap pending (rollback total).
		pending := 0
		for _, p := range invoices {
			got, err := f.Payment.Payments.GetByID(context.Background(), p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == domain.PaymentPending {
				pending++
			}
		}
		if pending != n-7 {
			t.Errorf("%d invoice pending; want %d", pending, n-7)
		}
	})

	t.Run("dua pembayar × 10 checkout serentak ke satu merchant → tanpa deadlock, total uang tetap", func(t *testing.T) {
		f := factory(t)
		svc := newService(f)
		m, _ := f.Payment.SeedMerchant(t)
		a, b := f.Wallet.SeedWallet(t, 100_000_00), f.Wallet.SeedWallet(t, 100_000_00)
		var invA, invB []domain.PaymentRequest
		for range n / 2 {
			invA, invB = append(invA, invoice(t, f, m, 1_000_00)), append(invB, invoice(t, f, m, 1_000_00))
		}
		// Banyak tx serentak mengunci invoice → wallet (A/B bergantian) → merchant yang sama.
		errs := repotest.RunParallel(t, f.Wallet, n, func(ctx context.Context, i int) error {
			w, p := a, invA[i/2]
			if i%2 == 1 {
				w, p = b, invB[i/2]
			}
			_, err := svc.Checkout(ctx, payment.CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: uuid.New()})
			return err
		})
		if slices.ContainsFunc(errs, func(err error) bool { return err != nil }) {
			t.Fatalf("errors: %v", errs)
		}
		total := walletBalance(t, f, a) + walletBalance(t, f, b) + merchantBalance(t, f, m)
		if total != 200_000_00 {
			t.Fatalf("total uang %s; want 200000.00", total)
		}
	})
}
