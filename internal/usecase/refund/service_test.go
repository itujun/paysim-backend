package refund

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/usecase/payment"
)

var fixedNow = time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)

type countNotifier struct{ n int }

func (c *countNotifier) Notify() { c.n++ }

type env struct {
	l        *memory.Ledger
	users    *memory.UserRepository
	pay      *payment.Service
	svc      *Service
	notifier *countNotifier
}

func newEnv(t *testing.T) *env {
	t.Helper()
	l := memory.NewLedger()
	n := &countNotifier{}
	clock := func() time.Time { return fixedNow }
	return &env{
		l: l, users: memory.NewUserRepository(l), notifier: n,
		pay: payment.NewService(payment.Deps{Merchants: l.Merchants(), Payments: l.PaymentRequests(), Wallets: l, Tx: l, Now: clock}, payment.Config{}),
		svc: NewService(Deps{Merchants: l.Merchants(), Tx: l, Notifier: n, Now: clock}),
	}
}

func (e *env) merchant(t *testing.T) domain.Merchant {
	t.Helper()
	u := domain.User{Email: uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	m := domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://toko.test/hook"}
	if err := e.users.CreateWithMerchant(context.Background(), &u, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// paidInvoice: invoice Rp amount milik m yang sudah dibayar wallet baru (saldo awal amount+extra).
func (e *env) paidInvoice(t *testing.T, m domain.Merchant, amount domain.Money) (domain.PaymentRequest, domain.Wallet) {
	t.Helper()
	p, err := e.pay.Create(context.Background(), payment.CreateInput{MerchantUserID: m.UserID, Amount: amount})
	if err != nil {
		t.Fatal(err)
	}
	w := e.l.AddWallet(uuid.Must(uuid.NewV7()), amount+1_00)
	if _, err := e.pay.Checkout(context.Background(), payment.CheckoutInput{UserID: w.UserID, PaymentID: p.ID, ReferenceID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	return p, w
}

func (e *env) refund(m domain.Merchant, p domain.PaymentRequest, reason string, ref uuid.UUID) (domain.Refund, error) {
	return e.svc.Create(context.Background(), CreateInput{MerchantUserID: m.UserID, PaymentID: p.ID, Reason: reason, ReferenceID: ref})
}

func (e *env) walletBalance(t *testing.T, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := e.l.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func (e *env) status(t *testing.T, id uuid.UUID) domain.PaymentStatus {
	t.Helper()
	p, _ := e.l.PaymentRequests().Get(id)
	return p.Status
}

func (e *env) events(typ domain.WebhookEventType) []domain.WebhookLog {
	var out []domain.WebhookLog
	for _, w := range e.l.Webhooks().All() {
		if w.EventType == typ {
			out = append(out, w)
		}
	}
	return out
}

func TestRefund_Success(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, w := e.paidInvoice(t, m, 25_000_50)
	ref := uuid.Must(uuid.NewV7())

	f, err := e.refund(m, p, "  Barang rusak  ", ref)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != domain.RefundSucceeded || f.FailureCode != nil || f.Amount != 25_000_50 || f.PaymentRequestID != p.ID ||
		f.ReferenceID != ref || *f.Reason != "Barang rusak" || !f.ProcessedAt.Equal(fixedNow) {
		t.Errorf("refund = %+v", f)
	}
	if got := e.walletBalance(t, w); got != 25_001_50 {
		t.Errorf("saldo pembayar %s; want dikembalikan penuh 25001.50", got)
	}
	if got := e.l.MerchantBalance(m.ID); got != 0 {
		t.Errorf("saldo merchant %s; want 0", got)
	}
	if e.status(t, p.ID) != domain.PaymentRefunded {
		t.Error("invoice bukan refunded")
	}
	counts := map[domain.TransactionType]int{}
	for _, en := range e.l.EntriesOfPayment(p.ID) {
		counts[en.Type]++
		if en.Type == domain.TransactionRefundIn && (en.BalanceAfter != 25_001_50 || *en.ReferenceID != ref) {
			t.Errorf("entri refund_in = %+v", en)
		}
	}
	if counts[domain.TransactionRefundIn] != 1 || counts[domain.TransactionRefundOut] != 1 {
		t.Errorf("entri ledger = %v", counts)
	}
	// Notifier hanya dipasang di service refund: satu sinyal untuk refund ini.
	ev := e.events(domain.WebhookRefundSucceeded)
	if len(ev) != 1 || ev[0].TargetURL != p.CallbackURL || e.notifier.n != 1 {
		t.Fatalf("webhook refund.succeeded = %d, notify = %d; want 1, 1", len(ev), e.notifier.n)
	}
	var env struct {
		Data struct {
			RefundID string `json:"refund_id"`
			Amount   string `json:"amount"`
			Status   string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ev[0].Payload, &env); err != nil || env.Data.RefundID != f.ID.String() || env.Data.Amount != "25000.50" || env.Data.Status != "succeeded" {
		t.Errorf("payload = %s", ev[0].Payload)
	}
}

func TestRefund_Idempotency(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, w := e.paidInvoice(t, m, 10_000_00)
	ref := uuid.Must(uuid.NewV7())
	first, err := e.refund(m, p, "", ref)
	if err != nil {
		t.Fatal(err)
	}
	// Retry key sama (state Redis hilang): hasil identik, tanpa credit kedua & tanpa event baru.
	again, err := e.refund(m, p, "", ref)
	if err != nil || again.ID != first.ID || again.Status != first.Status || !again.ProcessedAt.Equal(first.ProcessedAt) {
		t.Fatalf("retry = %+v err %v", again, err)
	}
	if got := e.walletBalance(t, w); got != 10_001_00 {
		t.Errorf("saldo %s; want dikredit sekali", got)
	}
	if n := len(e.events(domain.WebhookRefundSucceeded)); n != 1 || e.notifier.n != 1 {
		t.Errorf("event %d notify %d; want 1, 1", n, e.notifier.n)
	}
	// Key baru = aksi baru → invoice sudah refunded.
	if _, err := e.refund(m, p, "", uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrPaymentAlreadyRefunded) {
		t.Errorf("key baru: %v", err)
	}
	// Key yang sama untuk invoice lain = payload beda.
	p2, _ := e.paidInvoice(t, m, 1_00)
	if _, err := e.refund(m, p2, "", ref); !errors.Is(err, domain.ErrIdempotencyKeyReused) {
		t.Errorf("key sama invoice lain: %v", err)
	}
	if e.status(t, p2.ID) != domain.PaymentPaid {
		t.Error("invoice lain ikut di-refund")
	}
}

func TestRefund_Preconditions(t *testing.T) {
	e := newEnv(t)
	m, other := e.merchant(t), e.merchant(t)
	paid, _ := e.paidInvoice(t, m, 5_00)
	pending, err := e.pay.Create(context.Background(), payment.CreateInput{MerchantUserID: m.UserID, Amount: 5_00})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		caller domain.Merchant
		p      domain.PaymentRequest
		reason string
		want   error
	}{
		{"invoice merchant lain", other, paid, "", ErrPaymentNotFound},
		{"invoice tidak ada", m, domain.PaymentRequest{ID: uuid.Must(uuid.NewV7())}, "", ErrPaymentNotFound},
		{"belum dibayar", m, pending, "", domain.ErrPaymentNotRefundable},
		{"alasan 256 karakter", m, paid, strings.Repeat("a", 256), domain.ErrValidation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := e.refund(tc.caller, tc.p, tc.reason, uuid.Must(uuid.NewV7())); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
		})
	}
	if len(e.l.RefundsOf(paid.ID)) != 0 || len(e.l.RefundsOf(pending.ID)) != 0 || e.notifier.n != 0 {
		t.Error("prasyarat gagal meninggalkan baris refund / sinyal")
	}

	e.l.SetOwnerActive(m.UserID, false)
	if _, err := e.refund(m, paid, "", uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrAccountInactive) {
		t.Errorf("merchant nonaktif: %v", err)
	}
	if _, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: uuid.Must(uuid.NewV7()), PaymentID: paid.ID, ReferenceID: uuid.New()}); !errors.Is(err, ErrMerchantMissing) {
		t.Errorf("merchant hilang: %v", err)
	}
	if _, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: m.UserID, PaymentID: paid.ID}); !errors.Is(err, errMissingReference) {
		t.Errorf("tanpa reference: %v", err)
	}
}

func TestRefund_ExecutionFailureIsRecorded(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, w := e.paidInvoice(t, m, 10_000_00)
	e.l.SetMerchantBalance(m.ID, 9_999_99) // saldo merchant kurang 0.01

	f, err := e.refund(m, p, "", uuid.Must(uuid.NewV7()))
	if err != nil {
		t.Fatalf("eksekusi gagal harus tercatat, bukan error: %v", err)
	}
	if f.Status != domain.RefundFailed || f.FailureCode == nil || *f.FailureCode != domain.RefundInsufficientMerchantBalance {
		t.Fatalf("refund = %+v", f)
	}
	if e.walletBalance(t, w) != 1_00 || e.l.MerchantBalance(m.ID) != 9_999_99 || e.status(t, p.ID) != domain.PaymentPaid {
		t.Error("refund gagal mengubah saldo / status invoice")
	}
	if len(e.events(domain.WebhookRefundFailed)) != 1 || len(e.l.RefundsOf(p.ID)) != 1 || e.notifier.n != 1 {
		t.Fatal("refund gagal tanpa baris / webhook refund.failed / sinyal")
	}
	for _, en := range e.l.EntriesOfPayment(p.ID) {
		if en.Type == domain.TransactionRefundIn || en.Type == domain.TransactionRefundOut {
			t.Fatal("refund gagal menulis ledger")
		}
	}

	// Setelah saldo merchant cukup, refund (aksi baru) berhasil; refund gagal sebelumnya tetap tercatat.
	e.l.SetMerchantBalance(m.ID, 10_000_00)
	if f, err := e.refund(m, p, "", uuid.Must(uuid.NewV7())); err != nil || f.Status != domain.RefundSucceeded {
		t.Fatalf("refund ulang: %+v %v", f, err)
	}
	if n := len(e.l.RefundsOf(p.ID)); n != 2 {
		t.Errorf("%d baris refund; want 2 (failed + succeeded)", n)
	}

	// Saldo wallet pembayar di batas maksimum → wallet_balance_limit.
	p2, w2 := e.paidInvoice(t, m, 5_00)
	e.l.SetWalletBalance(w2.ID, domain.MaxMoney-1)
	f2, err := e.refund(m, p2, "", uuid.Must(uuid.NewV7()))
	if err != nil || f2.Status != domain.RefundFailed || *f2.FailureCode != domain.RefundWalletBalanceLimit {
		t.Fatalf("batas wallet: %+v %v", f2, err)
	}
	if e.l.MerchantBalance(m.ID) != 5_00 {
		t.Error("debit merchant tidak di-rollback saat credit wallet gagal")
	}
}

func TestRefund_InactivePayerStillReceivesMoney(t *testing.T) {
	e := newEnv(t)
	m := e.merchant(t)
	p, w := e.paidInvoice(t, m, 3_00)
	e.l.SetOwnerActive(w.UserID, false)
	if f, err := e.refund(m, p, "", uuid.Must(uuid.NewV7())); err != nil || f.Status != domain.RefundSucceeded {
		t.Fatalf("refund ke pembayar nonaktif: %+v %v", f, err)
	}
	if got := e.walletBalance(t, w); got != 4_00 {
		t.Errorf("saldo %s", got)
	}
}
