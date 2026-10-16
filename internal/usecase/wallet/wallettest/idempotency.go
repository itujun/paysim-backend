package wallettest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// RunIdempotencySuite menguji backstop reference_id (UUIDv5 Idempotency-Key) di bawah kontensi:
// state Redis hilang, N retry dengan reference SAMA tiba bersamaan langsung ke usecase. Yang
// pertama mendapat lock wallet melakukan mutasi; sisanya antre di lock yang sama, lalu membaca
// hasil commit-nya (READ COMMITTED) dan mengembalikan hasil yang identik tanpa mutasi kedua.
func RunIdempotencySuite(t *testing.T, factory func(t *testing.T) repotest.WalletFixture) {
	const n = 20

	t.Run("transfer: 20 retry serentak reference sama → debit tepat sekali, hasil identik", func(t *testing.T) {
		f := factory(t)
		from, to := f.SeedWallet(t, 100_000_00), f.SeedWallet(t, 0)
		svc := newService(f)
		in := wallet.TransferInput{FromUserID: from.UserID, ToWalletID: to.ID, Amount: 10_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
		results := make([]wallet.TransferResult, n)
		for i, err := range runParallel(t, f, n, func(ctx context.Context, i int) (err error) {
			results[i], err = svc.Transfer(ctx, in)
			return err
		}) {
			if err != nil {
				t.Fatalf("retry #%d: %v; want sukses (replay)", i, err)
			}
			if results[i] != results[0] {
				t.Fatalf("retry #%d = %+v; want identik %+v", i, results[i], results[0])
			}
		}
		if results[0].BalanceAfter != 90_000_00 {
			t.Errorf("balance_after = %s; want 90000.00", results[0].BalanceAfter)
		}
		if got, gotTo := balanceOf(t, f, from), balanceOf(t, f, to); got != 90_000_00 || gotTo != 10_000_00 {
			t.Errorf("saldo pengirim=%s penerima=%s; want 90000.00 / 10000.00", got, gotTo)
		}
		if a, b := len(f.LedgerOf(t, from.ID)), len(f.LedgerOf(t, to.ID)); a != 1 || b != 1 {
			t.Errorf("entri ledger pengirim=%d penerima=%d; want 1 / 1", a, b)
		}
	})

	t.Run("top-up simulasi: 20 retry serentak reference sama → credit tepat sekali, top-up sama", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 0)
		svc := newService(f)
		in := wallet.SimulateTopupInput{UserID: w.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())}
		results := make([]wallet.TopupResult, n)
		for i, err := range runParallel(t, f, n, func(ctx context.Context, i int) (err error) {
			results[i], err = svc.SimulateTopup(ctx, in)
			return err
		}) {
			if err != nil {
				t.Fatalf("retry #%d: %v; want sukses (replay)", i, err)
			}
		}
		// Satu hasil dibuat di memori Go, sisanya dibaca ulang dari DB: harus identik sampai
		// presisi waktu (JSON response replay = response pertama byte demi byte).
		for i, r := range results {
			if got, want := topupFingerprint(r), topupFingerprint(results[0]); got != want {
				t.Fatalf("retry #%d = %s; want identik %s", i, got, want)
			}
		}
		if got := balanceOf(t, f, w); got != 50_000_00 {
			t.Errorf("saldo = %s; want 50000.00", got)
		}
		tps := f.TopupsOf(t, w.ID)
		if len(tps) != 1 || tps[0].OrderID != domain.SimulatedOrderID(in.ReferenceID) || len(f.LedgerOf(t, w.ID)) != 1 {
			t.Errorf("topups=%+v ledger=%d; want 1 top-up order_id SIM-<reference>, 1 entri", tps, len(f.LedgerOf(t, w.ID)))
		}
	})
}

// topupFingerprint: field yang tampil di response top-up, waktu dalam format JSON (UTC, RFC3339Nano).
func topupFingerprint(r wallet.TopupResult) string {
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	settled := "<nil>"
	if r.Topup.SettledAt != nil {
		settled = ts(*r.Topup.SettledAt)
	}
	return fmt.Sprintf("id=%s amount=%s status=%s source=%s expires=%s settled=%s",
		r.Topup.ID, r.Topup.Amount, r.Topup.Status, r.Topup.Source, ts(r.ExpiresAt), settled)
}
