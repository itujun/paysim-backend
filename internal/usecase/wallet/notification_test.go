package wallet

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
)

// seedPending membuat top-up pending lewat jalur asli CreateTopup.
func (e *topupEnv) seedPending(t *testing.T, amount domain.Money) (domain.Wallet, domain.Topup) {
	t.Helper()
	w := e.seed()
	res, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: amount})
	if err != nil {
		t.Fatal(err)
	}
	return w, res.Topup
}

func (e *topupEnv) notify(tp domain.Topup, status domain.TopupStatus, gatewayStatus string) error {
	e.gateway.notif = domain.TopupNotification{OrderID: tp.OrderID, Amount: tp.Amount, Status: status, GatewayStatus: gatewayStatus}
	return e.svc.HandleTopupNotification(context.Background(), []byte(`{}`))
}

func (e *topupEnv) stored(t *testing.T, tp domain.Topup) domain.Topup {
	t.Helper()
	got, ok := e.ledger.Topups().Get(tp.ID)
	if !ok {
		t.Fatalf("top-up %s hilang", tp.ID)
	}
	return got
}

func TestHandleTopupNotification_TerminalTransitions(t *testing.T) {
	for _, tc := range []struct {
		gateway string
		status  domain.TopupStatus
	}{{"deny", domain.TopupFailed}, {"cancel", domain.TopupFailed}, {"expire", domain.TopupExpired}} {
		t.Run(tc.gateway, func(t *testing.T) {
			e := newTopupEnv()
			w, tp := e.seedPending(t, 50_000_00)
			if err := e.notify(tp, tc.status, tc.gateway); err != nil {
				t.Fatal(err)
			}
			got := e.stored(t, tp)
			if got.Status != tc.status || got.SettledAt != nil || !got.UpdatedAt.Equal(fixedNow) {
				t.Errorf("top-up = %+v; want %s", got, tc.status)
			}
			if b, _ := e.ledger.GetByUserID(context.Background(), w.UserID); b.Balance != 0 || len(e.ledger.EntriesOf(w.ID)) != 0 {
				t.Error("status gagal/expired mengubah saldo atau ledger")
			}
		})
	}
}

// Notifikasi pending & duplikat = sukses tanpa perubahan (gateway berhenti mengulang).
func TestHandleTopupNotification_NoOps(t *testing.T) {
	e := newTopupEnv()
	_, tp := e.seedPending(t, 50_000_00)

	if err := e.notify(tp, domain.TopupPending, "pending"); err != nil {
		t.Fatal(err)
	}
	if got := e.stored(t, tp); got.Status != domain.TopupPending {
		t.Fatalf("pending mengubah status: %+v", got)
	}
	if err := e.notify(tp, domain.TopupExpired, "expire"); err != nil {
		t.Fatal(err)
	}
	first := e.stored(t, tp)
	for _, st := range []struct {
		s domain.TopupStatus
		g string
	}{{domain.TopupExpired, "expire"}, {domain.TopupPending, "pending"}, {domain.TopupFailed, "cancel"}} {
		if err := e.notify(tp, st.s, st.g); err != nil {
			t.Errorf("%s setelah expired: err = %v; want nil (no-op)", st.g, err)
		}
	}
	if got := e.stored(t, tp); got != first {
		t.Errorf("notifikasi terlambat mengubah top-up: %+v → %+v", first, got)
	}
}

func (e *topupEnv) balance(t *testing.T, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := e.ledger.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

// assertCreditedOnce: saldo naik tepat sekali, tepat satu entri ledger topup yang menunjuk
// top-up ini, dan status success + settled_at — semuanya dari commit yang sama.
func (e *topupEnv) assertCreditedOnce(t *testing.T, w domain.Wallet, tp domain.Topup, start domain.Money) {
	t.Helper()
	if got := e.balance(t, w); got != start+tp.Amount {
		t.Errorf("saldo = %s; want %s (credit tepat sekali)", got, start+tp.Amount)
	}
	entries := e.ledger.EntriesOf(w.ID)
	if len(entries) != 1 {
		t.Fatalf("entri ledger = %d; want 1", len(entries))
	}
	en := entries[0]
	if en.Type != domain.TransactionTopup || en.Amount != tp.Amount || en.BalanceAfter != start+tp.Amount ||
		en.ReferenceID == nil || *en.ReferenceID != tp.ID {
		t.Errorf("entri = %+v; want topup %s, balance_after %s, reference_id = topups.id %s", en, tp.Amount, start+tp.Amount, tp.ID)
	}
	got := e.stored(t, tp)
	if got.Status != domain.TopupSuccess || got.SettledAt == nil || !got.SettledAt.Equal(fixedNow) {
		t.Errorf("top-up = %+v; want success, settled_at = now", got)
	}
}

func (e *topupEnv) assertUncredited(t *testing.T, w domain.Wallet, tp domain.Topup, start domain.Money) {
	t.Helper()
	if got := e.balance(t, w); got != start {
		t.Errorf("saldo = %s; want tetap %s", got, start)
	}
	if n := len(e.ledger.EntriesOf(w.ID)); n != 0 {
		t.Errorf("entri ledger = %d; want 0", n)
	}
	if got := e.stored(t, tp); got.Status != domain.TopupPending || got.SettledAt != nil {
		t.Errorf("top-up = %+v; want tetap pending (rollback total)", got)
	}
}

func TestHandleTopupNotification_SettlementCredits(t *testing.T) {
	for _, gw := range []string{"settlement", "capture"} { // capture = kartu dengan fraud_status accept
		t.Run(gw, func(t *testing.T) {
			e := newTopupEnv()
			w, tp := e.seedPending(t, 50_000_00)
			if err := e.notify(tp, domain.TopupSuccess, gw); err != nil {
				t.Fatal(err)
			}
			e.assertCreditedOnce(t, w, tp, 0)

			// Duplikat setelah success → no-op (tanpa credit kedua).
			if err := e.notify(tp, domain.TopupSuccess, gw); err != nil {
				t.Fatalf("duplikat: err = %v", err)
			}
			e.assertCreditedOnce(t, w, tp, 0)
		})
	}
}

// Pemilik nonaktif tetap di-credit: uang sudah dibayar di gateway.
func TestHandleTopupNotification_CreditsInactiveOwner(t *testing.T) {
	e := newTopupEnv()
	w, tp := e.seedPending(t, 50_000_00)
	e.ledger.SetOwnerActive(w.UserID, false)
	if err := e.notify(tp, domain.TopupSuccess, "settlement"); err != nil {
		t.Fatal(err)
	}
	e.assertCreditedOnce(t, w, tp, 0)
}

// Midtrans bisa mengirim settlement yang sama berkali-kali secara paralel. Di memory, mutex
// global WithinTx menyerialkan semuanya; di Postgres yang menjaga adalah lock baris topups (FOR NO KEY UPDATE)
// (diverifikasi e2e manual + mutation test di T1.15, otomatis di T1.18).
func TestHandleTopupNotification_ConcurrentSettlementCreditsOnce(t *testing.T) {
	e := newTopupEnv()
	w, tp := e.seedPending(t, 50_000_00)
	e.gateway.notif = domain.TopupNotification{OrderID: tp.OrderID, Amount: tp.Amount, Status: domain.TopupSuccess, GatewayStatus: "settlement"}

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	start := make(chan struct{})
	for range 20 {
		wg.Go(func() {
			<-start
			errs <- e.svc.HandleTopupNotification(context.Background(), nil)
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("err = %v; want nil (duplikat = no-op)", err)
		}
	}
	e.assertCreditedOnce(t, w, tp, 0)
}

// Credit melewati MaxMoney → rollback total (status tetap pending, saldo & ledger utuh).
func TestHandleTopupNotification_OverflowRollsBack(t *testing.T) {
	e := newTopupEnv()
	w, tp := e.seedPending(t, 50_000_00)
	start := domain.MaxMoney - 10_000_00
	if err := e.ledger.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		return r.Wallets.UpdateBalance(ctx, w.ID, start)
	}); err != nil {
		t.Fatal(err)
	}

	err := e.notify(tp, domain.TopupSuccess, "settlement")
	if !errors.Is(err, domain.ErrMoneyOverflow) {
		t.Fatalf("err = %v; want ErrMoneyOverflow", err)
	}
	e.assertUncredited(t, w, tp, start)
}

// Insert ledger gagal setelah saldo di-update → saldo & status ikut rollback.
func TestHandleTopupNotification_LedgerFailureRollsBack(t *testing.T) {
	e := newTopupEnv()
	w, tp := e.seedPending(t, 50_000_00)
	e.svc.tx = &spyTx{inner: e.ledger, failInsert: 1}

	if err := e.notify(tp, domain.TopupSuccess, "settlement"); !errors.Is(err, errInjected) {
		t.Fatalf("err = %v; want errInjected", err)
	}
	e.assertUncredited(t, w, tp, 0)
}

// Settlement untuk top-up yang sudah failed (mis. ditandai PaySim karena timeout Snap) =
// uang masuk di gateway tanpa credit. Tidak boleh diterapkan diam-diam ATAU ditelan senyap.
func TestHandleTopupNotification_StatusConflict(t *testing.T) {
	e := newTopupEnv()
	_, tp := e.seedPending(t, 50_000_00)
	if err := e.notify(tp, domain.TopupFailed, "deny"); err != nil {
		t.Fatal(err)
	}
	err := e.notify(tp, domain.TopupSuccess, "settlement")
	if !errors.Is(err, domain.ErrTopupStatusConflict) {
		t.Fatalf("err = %v; want ErrTopupStatusConflict", err)
	}
	if got := e.stored(t, tp); got.Status != domain.TopupFailed {
		t.Errorf("status = %s; want tetap failed", got.Status)
	}
}

func TestHandleTopupNotification_AmountMismatch(t *testing.T) {
	e := newTopupEnv()
	_, tp := e.seedPending(t, 50_000_00)
	e.gateway.notif = domain.TopupNotification{OrderID: tp.OrderID, Amount: 5_000_000_00, Status: domain.TopupFailed, GatewayStatus: "deny"}
	err := e.svc.HandleTopupNotification(context.Background(), nil)
	if !errors.Is(err, domain.ErrTopupAmountMismatch) {
		t.Fatalf("err = %v; want ErrTopupAmountMismatch", err)
	}
	if got := e.stored(t, tp); got.Status != domain.TopupPending {
		t.Errorf("status = %s; nominal beda tidak boleh diterapkan", got.Status)
	}
}

func TestHandleTopupNotification_UnknownOrder(t *testing.T) {
	e := newTopupEnv()
	e.gateway.notif = domain.TopupNotification{OrderID: "smoke-1792097608", Amount: 10_000_00, Status: domain.TopupFailed}
	if err := e.svc.HandleTopupNotification(context.Background(), nil); !errors.Is(err, ErrTopupNotFound) {
		t.Fatalf("err = %v; want ErrTopupNotFound", err)
	}
}

// Signature salah / payload rusak / status diabaikan: DB tidak disentuh sama sekali.
func TestHandleTopupNotification_RejectedBeforeDB(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*fakeGateway)
		want  error
	}{
		{"signature", func(g *fakeGateway) { g.parseErr = fmt.Errorf("midtrans: %w", domain.ErrInvalidSignature) }, domain.ErrInvalidSignature},
		{"payload", func(g *fakeGateway) { g.parseErr = fmt.Errorf("midtrans: %w", domain.ErrInvalidNotification) }, domain.ErrInvalidNotification},
		{"diabaikan", func(g *fakeGateway) {
			g.notif = domain.TopupNotification{OrderID: "x", Amount: 1, GatewayStatus: "chargeback"}
		}, ErrNotificationIgnored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTopupEnv()
			tx := &spyTx{inner: e.ledger}
			e.svc.tx = tx
			tc.setup(e.gateway)
			if err := e.svc.HandleTopupNotification(context.Background(), nil); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
			if tx.calls != 0 {
				t.Errorf("WithinTx dipanggil %d kali; want 0 (tolak sebelum DB)", tx.calls)
			}
		})
	}
}

// Midtrans bisa mengirim notifikasi yang sama berkali-kali secara paralel: semua sukses,
// status hanya berubah sekali.
func TestHandleTopupNotification_ConcurrentDuplicates(t *testing.T) {
	e := newTopupEnv()
	_, tp := e.seedPending(t, 50_000_00)
	e.gateway.notif = domain.TopupNotification{OrderID: tp.OrderID, Amount: tp.Amount, Status: domain.TopupExpired, GatewayStatus: "expire"}

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Go(func() { errs <- e.svc.HandleTopupNotification(context.Background(), nil) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("err = %v; want nil", err)
		}
	}
	if got := e.stored(t, tp); got.Status != domain.TopupExpired {
		t.Errorf("status = %s; want expired", got.Status)
	}
}
