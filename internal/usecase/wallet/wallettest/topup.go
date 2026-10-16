package wallettest

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// RunTopupSuite menguji jalur credit top-up (webhook Midtrans + simulasi) di bawah konkurensi
// dan rollback, memakai usecase asli. Yang dijaga di Postgres: lock baris topups
// (LockTopupByOrderID) sebagai gerbang credit-tepat-sekali, tanpa deadlock FK antara
// simulasi (wallet → INSERT topups) dan webhook (topups → wallet), dan rollback total.
func RunTopupSuite(t *testing.T, factory func(t *testing.T) repotest.WalletFixture) {
	const amount = domain.Money(50_000_00)

	// seedPending: top-up Midtrans pending lewat jalur asli CreateTopup.
	seedPending := func(t *testing.T, f repotest.WalletFixture, w domain.Wallet, amt domain.Money) domain.Topup {
		t.Helper()
		res, err := newService(f).CreateTopup(context.Background(), wallet.TopupInput{UserID: w.UserID, Amount: amt})
		if err != nil {
			t.Fatal(err)
		}
		return res.Topup
	}
	stored := func(t *testing.T, f repotest.WalletFixture, w domain.Wallet, tp domain.Topup) domain.Topup {
		t.Helper()
		got, err := f.Topups.GetForUser(context.Background(), tp.ID, w.UserID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Deterministik (channel, bukan timing): tx A memegang lock top-up dan mengubah statusnya;
	// tx B mengunci top-up yang sama → tertahan sampai A commit, lalu membaca status hasil A.
	// Tanpa lock, B membaca status pending basi → dua notifikasi sama-sama meng-credit.
	t.Run("lock top-up menahan notifikasi kedua sampai yang pertama commit", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 0)
		tp := seedPending(t, f, w, amount)
		var bSaw domain.TopupStatus
		repotest.RequireBlocks(t, f.Tx,
			func(ctx context.Context, r domain.Repos) error {
				locked, err := r.Topups.LockByOrderID(ctx, tp.OrderID)
				if err != nil {
					return err
				}
				if _, err := locked.Apply(domain.TopupFailed, locked.CreatedAt); err != nil {
					return err
				}
				return r.Topups.UpdateStatus(ctx, locked)
			},
			func(ctx context.Context, r domain.Repos) error {
				locked, err := r.Topups.LockByOrderID(ctx, tp.OrderID)
				bSaw = locked.Status
				return err
			})
		if bSaw != domain.TopupFailed {
			t.Errorf("tx kedua membaca status %q; want failed (hasil commit tx pertama)", bSaw)
		}
	})

	t.Run("N settlement serentak untuk satu order → credit tepat sekali", func(t *testing.T) {
		const n = 20
		f := factory(t)
		w := f.SeedWallet(t, 0)
		tp := seedPending(t, f, w, amount)
		svc := newService(f)
		body := notification(tp, domain.TopupSuccess, "settlement")
		for i, err := range runParallel(t, f, n, func(ctx context.Context, _ int) error {
			return svc.HandleTopupNotification(ctx, body)
		}) {
			if err != nil {
				t.Errorf("notifikasi #%d: %v; want nil (duplikat = no-op)", i, err)
			}
		}
		if got := balanceOf(t, f, w); got != amount {
			t.Errorf("saldo = %s; want %s (satu pembayaran = satu credit)", got, amount)
		}
		entries := f.LedgerOf(t, w.ID)
		if len(entries) != 1 || entries[0].Type != domain.TransactionTopup || entries[0].ReferenceID == nil || *entries[0].ReferenceID != tp.ID {
			t.Errorf("ledger = %+v; want tepat 1 entri topup dengan reference_id = topups.id", entries)
		}
		if got := stored(t, f, w, tp); got.Status != domain.TopupSuccess || got.SettledAt == nil {
			t.Errorf("top-up = %+v; want success dengan settled_at", got)
		}
	})

	// settlement dan expire untuk order sama tiba bersamaan: hanya satu keputusan final menang;
	// sisanya no-op (sama) atau ErrTopupStatusConflict (berlawanan). Saldo konsisten dengan status.
	t.Run("settlement ∥ expire serentak → satu keputusan final, saldo konsisten", func(t *testing.T) {
		const n = 20
		f := factory(t)
		w := f.SeedWallet(t, 0)
		tp := seedPending(t, f, w, amount)
		svc := newService(f)
		bodies := [][]byte{notification(tp, domain.TopupSuccess, "settlement"), notification(tp, domain.TopupExpired, "expire")}
		for i, err := range runParallel(t, f, n, func(ctx context.Context, i int) error {
			return svc.HandleTopupNotification(ctx, bodies[i%2])
		}) {
			if err != nil && !errors.Is(err, domain.ErrTopupStatusConflict) {
				t.Errorf("notifikasi #%d: %v; want nil atau ErrTopupStatusConflict", i, err)
			}
		}
		got := stored(t, f, w, tp)
		wantBalance, wantEntries := domain.Money(0), 0
		switch got.Status {
		case domain.TopupSuccess:
			wantBalance, wantEntries = amount, 1
		case domain.TopupExpired:
		default:
			t.Fatalf("status akhir = %q; want success atau expired", got.Status)
		}
		if b, n := balanceOf(t, f, w), len(f.LedgerOf(t, w.ID)); b != wantBalance || n != wantEntries {
			t.Errorf("status %s: saldo = %s, entri = %d; want %s, %d", got.Status, b, n, wantBalance, wantEntries)
		}
	})

	// Deadlock FK T1.16: simulasi (lock wallet → INSERT topups) dan webhook (lock topups → lock
	// wallet) pada wallet yang sama. Semua wajib sukses; rantai balance_after membuktikan credit
	// serial dan created_at mengikuti urutan lock.
	t.Run("campuran simulasi + settlement serentak di wallet sama → tanpa deadlock", func(t *testing.T) {
		const sims, settles, settleAmt = 20, 10, domain.Money(20_000_00)
		f := factory(t)
		w := f.SeedWallet(t, 0)
		pending := make([]domain.Topup, settles)
		for i := range pending {
			pending[i] = seedPending(t, f, w, settleAmt)
		}
		svc := newService(f)
		for i, err := range runParallel(t, f, sims+settles, func(ctx context.Context, i int) error {
			if i < settles {
				return svc.HandleTopupNotification(ctx, notification(pending[i], domain.TopupSuccess, "settlement"))
			}
			_, err := svc.SimulateTopup(ctx, wallet.SimulateTopupInput{UserID: w.UserID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7())})
			return err
		}) {
			if err != nil {
				t.Errorf("operasi #%d: %v; want sukses (tanpa deadlock)", i, err)
			}
		}
		if got, want := balanceOf(t, f, w), sims*amount+settles*settleAmt; got != want {
			t.Errorf("saldo = %s; want %s", got, want)
		}
		entries := f.LedgerOf(t, w.ID)
		if len(entries) != sims+settles {
			t.Fatalf("entri = %d; want %d", len(entries), sims+settles)
		}
		assertLedgerChain(t, entries, 0)
	})

	t.Run("simulasi serentak di wallet sama → saldo = N × nominal, rantai lengkap", func(t *testing.T) {
		const n = 20
		f := factory(t)
		w := f.SeedWallet(t, 0)
		svc := newService(f)
		for i, err := range runParallel(t, f, n, func(ctx context.Context, _ int) error {
			_, err := svc.SimulateTopup(ctx, wallet.SimulateTopupInput{UserID: w.UserID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7())})
			return err
		}) {
			if err != nil {
				t.Errorf("top-up #%d: %v", i, err)
			}
		}
		if got := balanceOf(t, f, w); got != n*amount {
			t.Errorf("saldo = %s; want %s", got, n*amount)
		}
		entries := f.LedgerOf(t, w.ID)
		if len(entries) != n {
			t.Fatalf("entri ledger = %d; want %d", len(entries), n)
		}
		for _, en := range entries {
			if en.Type != domain.TransactionTopupSimulated || en.ReferenceID == nil {
				t.Errorf("entri = %+v; want topup_simulated dengan reference_id", en)
			}
		}
		assertLedgerChain(t, entries, 0)
	})

	// Overflow saat credit: seluruh tx rollback. Webhook → top-up tetap pending (bisa direkonsiliasi);
	// simulasi → baris topups yang baru disisipkan ikut batal.
	nearMax := domain.MaxMoney - amount + 1
	t.Run("settlement overflow → rollback, top-up tetap pending", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, nearMax)
		tp := seedPending(t, f, w, amount)
		err := newService(f).HandleTopupNotification(context.Background(), notification(tp, domain.TopupSuccess, "settlement"))
		if !errors.Is(err, domain.ErrMoneyOverflow) {
			t.Fatalf("err = %v; want ErrMoneyOverflow", err)
		}
		if got := stored(t, f, w, tp); got.Status != domain.TopupPending || got.SettledAt != nil {
			t.Errorf("top-up = %+v; want tetap pending", got)
		}
		if b, n := balanceOf(t, f, w), len(f.LedgerOf(t, w.ID)); b != nearMax || n != 0 {
			t.Errorf("saldo = %s, entri = %d; want %s, 0", b, n, nearMax)
		}
	})

	t.Run("simulasi overflow → rollback termasuk baris topups", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, nearMax)
		_, err := newService(f).SimulateTopup(context.Background(), wallet.SimulateTopupInput{UserID: w.UserID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7())})
		if !errors.Is(err, domain.ErrMoneyOverflow) {
			t.Fatalf("err = %v; want ErrMoneyOverflow", err)
		}
		if tps := f.TopupsOf(t, w.ID); len(tps) != 0 {
			t.Errorf("baris topups = %+v; want kosong (INSERT ikut rollback)", tps)
		}
		if b, n := balanceOf(t, f, w), len(f.LedgerOf(t, w.ID)); b != nearMax || n != 0 {
			t.Errorf("saldo = %s, entri = %d; want %s, 0", b, n, nearMax)
		}
	})
}
