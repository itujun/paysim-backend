package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// invoice: merchant baru + invoice pending Rp amount (berlaku 1 jam sejak fixedNow).
func (e *env) invoice(t *testing.T, amount domain.Money) (domain.Merchant, domain.PaymentRequest) {
	t.Helper()
	m := e.merchant(t)
	p, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: m.UserID, Amount: amount, ExpiresIn: ptr(int64(3600))})
	if err != nil {
		t.Fatal(err)
	}
	return m, p
}

func (e *env) payer(balance domain.Money) domain.Wallet {
	return e.ledger.AddWallet(uuid.Must(uuid.NewV7()), balance)
}

func (e *env) pay(w domain.Wallet, p domain.PaymentRequest, ref uuid.UUID) (CheckoutResult, error) {
	return e.svc.Checkout(context.Background(), CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: ref})
}

func (e *env) walletBalance(t *testing.T, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := e.ledger.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func (e *env) status(t *testing.T, id uuid.UUID) domain.PaymentStatus {
	t.Helper()
	p, ok := e.ledger.PaymentRequests().Get(id)
	if !ok {
		t.Fatal("invoice hilang")
	}
	return p.Status
}

func TestCheckout_Success(t *testing.T) {
	e := newEnv(t, Config{})
	m, p := e.invoice(t, 25_000_50)
	w := e.payer(100_000_00)
	ref := uuid.Must(uuid.NewV7())

	res, err := e.pay(w, p, ref)
	if err != nil {
		t.Fatal(err)
	}
	if res.Payment.Status != domain.PaymentPaid || res.Payment.PaidAt == nil || !res.Payment.PaidAt.Equal(fixedNow) ||
		res.ReferenceID != ref || res.WalletID != w.ID || res.BalanceAfter != 74_999_50 {
		t.Errorf("hasil salah: %+v", res)
	}
	if got := e.walletBalance(t, w); got != 74_999_50 {
		t.Errorf("saldo wallet = %v", got)
	}
	if got := e.ledger.MerchantBalance(m.ID); got != 25_000_50 {
		t.Errorf("saldo merchant = %v", got)
	}
	stored, _ := e.ledger.PaymentRequests().Get(p.ID)
	if stored.Status != domain.PaymentPaid || stored.PaidByUserID == nil || *stored.PaidByUserID != w.UserID {
		t.Errorf("invoice tersimpan = %+v", stored)
	}
	entries := e.ledger.EntriesOfPayment(p.ID)
	if len(entries) != 2 {
		t.Fatalf("%d entri ledger; want 2", len(entries))
	}
	want := map[domain.TransactionType]domain.Money{domain.TransactionPaymentOut: 74_999_50, domain.TransactionPaymentIn: 25_000_50}
	for _, en := range entries {
		if en.Amount != 25_000_50 || en.BalanceAfter != want[en.Type] || en.ReferenceID == nil || *en.ReferenceID != ref {
			t.Errorf("entri %s salah: %+v", en.Type, en)
		}
	}
}

func TestCheckout_RetrySameUserIsReconstructed(t *testing.T) {
	e := newEnv(t, Config{})
	m, p := e.invoice(t, 10_000_00)
	w := e.payer(50_000_00)
	first, err := e.pay(w, p, uuid.Must(uuid.NewV7()))
	if err != nil {
		t.Fatal(err)
	}
	// Key berbeda (tab lain / reload): tetap hasil yang sama, tanpa debit kedua — bahkan setelah
	// akun dinonaktifkan dan jam bergeser melewati batas invoice.
	e.ledger.SetOwnerActive(w.UserID, false)
	e.svc.now = func() time.Time { return fixedNow.Add(2 * time.Hour) }
	for _, ref := range []uuid.UUID{first.ReferenceID, uuid.Must(uuid.NewV7())} {
		again, err := e.pay(w, p, ref)
		if err != nil {
			t.Fatalf("retry: %v", err)
		}
		if again.ReferenceID != first.ReferenceID || again.BalanceAfter != first.BalanceAfter ||
			!again.Payment.PaidAt.Equal(*first.Payment.PaidAt) || again.WalletID != first.WalletID {
			t.Errorf("retry tidak identik: %+v vs %+v", again, first)
		}
	}
	if got := e.walletBalance(t, w); got != 40_000_00 {
		t.Errorf("saldo = %v; want didebit sekali", got)
	}
	if got := e.ledger.MerchantBalance(m.ID); got != 10_000_00 {
		t.Errorf("merchant = %v; want dikredit sekali", got)
	}
	if n := len(e.ledger.EntriesOfPayment(p.ID)); n != 2 {
		t.Errorf("%d entri; want 2", n)
	}
}

func TestCheckout_Rejections(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env, w domain.Wallet, m domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest
		want  error
		// status invoice setelah penolakan (dibandingkan dengan sebelum)
	}{
		{"dibayar user lain", func(e *env, _ domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			if _, err := e.pay(e.payer(100_000_00), p, uuid.Must(uuid.NewV7())); err != nil {
				panic(err)
			}
			return p
		}, domain.ErrPaymentAlreadyPaid},
		{"sudah refunded (pembayar sama)", func(e *env, w domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); err != nil {
				panic(err)
			}
			stored, _ := e.ledger.PaymentRequests().Get(p.ID)
			if err := stored.MarkRefunded(fixedNow); err != nil {
				panic(err)
			}
			e.ledger.PaymentRequests().Put(stored)
			return p
		}, domain.ErrPaymentAlreadyPaid},
		{"lewat batas (scanner belum jalan)", func(e *env, _ domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			e.svc.now = func() time.Time { return p.ExpiresAt }
			return p
		}, domain.ErrPaymentExpired},
		{"status expired", func(e *env, _ domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			stored, _ := e.ledger.PaymentRequests().Get(p.ID)
			stored.Expire(stored.ExpiresAt)
			e.ledger.PaymentRequests().Put(stored)
			return p
		}, domain.ErrPaymentExpired},
		{"saldo kurang", func(e *env, _ domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			return p
		}, domain.ErrInsufficientBalance},
		{"pembayar nonaktif", func(e *env, w domain.Wallet, _ domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			e.ledger.SetOwnerActive(w.UserID, false)
			return p
		}, domain.ErrAccountInactive},
		{"merchant nonaktif", func(e *env, _ domain.Wallet, m domain.Merchant, p domain.PaymentRequest) domain.PaymentRequest {
			e.ledger.SetOwnerActive(m.UserID, false)
			return p
		}, domain.ErrMerchantInactive},
		{"invoice tidak ada", func(*env, domain.Wallet, domain.Merchant, domain.PaymentRequest) domain.PaymentRequest {
			return domain.PaymentRequest{ID: uuid.Must(uuid.NewV7())}
		}, ErrPaymentNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, Config{})
			m, p := e.invoice(t, 30_000_00)
			balance := domain.Money(50_000_00)
			if errors.Is(tc.want, domain.ErrInsufficientBalance) {
				balance = 29_999_99
			}
			w := e.payer(balance)
			target := tc.setup(e, w, m, p)
			wBefore, mBefore := e.walletBalance(t, w), e.ledger.MerchantBalance(m.ID)
			entriesBefore := len(e.ledger.EntriesOfPayment(p.ID))
			statusBefore := e.status(t, p.ID)

			_, err := e.pay(w, target, uuid.Must(uuid.NewV7()))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
			// Rollback total: saldo, ledger, status invoice tidak berubah.
			if e.walletBalance(t, w) != wBefore || e.ledger.MerchantBalance(m.ID) != mBefore ||
				len(e.ledger.EntriesOfPayment(p.ID)) != entriesBefore || e.status(t, p.ID) != statusBefore {
				t.Error("penolakan mengubah data")
			}
		})
	}
}

func TestCheckout_MerchantBalanceLimit(t *testing.T) {
	e := newEnv(t, Config{})
	m, p := e.invoice(t, 2_00)
	// Saldo merchant tepat di bawah batas: credit 2.00 melewati MaxMoney.
	e.ledger.SetMerchantBalance(m.ID, domain.MaxMoney-1_00)
	w := e.payer(10_00)
	if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrMoneyOverflow) {
		t.Fatalf("err = %v; want ErrMoneyOverflow", err)
	}
	if e.walletBalance(t, w) != 10_00 || e.status(t, p.ID) != domain.PaymentPending {
		t.Error("overflow tidak me-rollback debit/status")
	}
}

func TestCheckout_WiringErrors(t *testing.T) {
	e := newEnv(t, Config{})
	_, p := e.invoice(t, 1_00)
	if _, err := e.svc.Checkout(context.Background(), CheckoutInput{UserID: uuid.Must(uuid.NewV7()), PaymentID: p.ID, ReferenceID: uuid.Must(uuid.NewV7())}); !errors.Is(err, ErrWalletMissing) {
		t.Errorf("tanpa wallet: %v", err)
	}
	w := e.payer(10_00)
	if _, err := e.pay(w, p, uuid.Nil); !errors.Is(err, errMissingReference) {
		t.Errorf("tanpa reference: %v", err)
	}
	if e.status(t, p.ID) != domain.PaymentPending {
		t.Error("invoice berubah")
	}
}

func TestGetCheckout(t *testing.T) {
	e := newEnv(t, Config{})
	m, p := e.invoice(t, 5_000_00)
	w := e.payer(10_000_00)

	v, err := e.svc.GetCheckout(context.Background(), w.UserID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.MerchantName != m.BusinessName || v.Payment.ID != p.ID || v.Payment.Status != domain.PaymentPending || v.PaidByMe {
		t.Errorf("view = %+v", v)
	}
	if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.GetCheckout(context.Background(), w.UserID, p.ID); !v.PaidByMe || v.Payment.Status != domain.PaymentPaid {
		t.Errorf("setelah bayar: %+v", v)
	}
	if v, _ := e.svc.GetCheckout(context.Background(), uuid.Must(uuid.NewV7()), p.ID); v.PaidByMe {
		t.Error("PaidByMe true untuk user lain")
	}

	_, p2 := e.invoice(t, 1_00)
	e.svc.now = func() time.Time { return p2.ExpiresAt }
	if v, _ := e.svc.GetCheckout(context.Background(), w.UserID, p2.ID); v.Payment.Status != domain.PaymentExpired {
		t.Errorf("status efektif = %s; want expired (lewat batas, scanner belum jalan)", v.Payment.Status)
	}
	if e.status(t, p2.ID) != domain.PaymentPending {
		t.Error("GetCheckout mengubah data tersimpan")
	}
	if _, err := e.svc.GetCheckout(context.Background(), w.UserID, uuid.Must(uuid.NewV7())); !errors.Is(err, ErrPaymentNotFound) {
		t.Errorf("tidak ada: %v", err)
	}
}

func TestCheckout_EnqueuesWebhookOnce(t *testing.T) {
	e := newEnv(t, Config{})
	m, p := e.invoice(t, 10_000_00)
	w := e.payer(50_000_00)
	if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); err != nil { // rekonstruksi: tanpa event baru
		t.Fatal(err)
	}
	all := e.ledger.Webhooks().All()
	if len(all) != 1 || all[0].EventType != domain.WebhookPaymentSucceeded || all[0].MerchantID != m.ID ||
		all[0].Status != domain.WebhookPending || all[0].TargetURL != p.CallbackURL {
		t.Fatalf("outbox = %+v; want satu payment.succeeded pending", all)
	}
	// Checkout gagal (saldo kurang) → rollback, tanpa event.
	_, p2 := e.invoice(t, 10_000_00)
	if _, err := e.pay(e.payer(1), p2, uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrInsufficientBalance) {
		t.Fatal(err)
	}
	if n := len(e.ledger.Webhooks().All()); n != 1 {
		t.Errorf("%d event; want 1 (checkout gagal tidak meninggalkan event)", n)
	}
}

type countNotifier struct{ n int }

func (c *countNotifier) Notify() { c.n++ }

// Dispatcher dibangunkan hanya untuk pembayaran baru (event baru di outbox), bukan rekonstruksi.
func TestCheckout_NotifiesDispatcherOnlyForNewPayment(t *testing.T) {
	e := newEnv(t, Config{})
	n := &countNotifier{}
	e.svc.notifier = n
	_, p := e.invoice(t, 1_00)
	w := e.payer(10_00)
	for range 3 {
		if _, err := e.pay(w, p, uuid.Must(uuid.NewV7())); err != nil {
			t.Fatal(err)
		}
	}
	if n.n != 1 {
		t.Fatalf("Notify %d kali; want 1", n.n)
	}
}
