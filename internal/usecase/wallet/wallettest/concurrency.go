// Package wallettest berisi test konkurensi transfer yang dijalankan terhadap setiap
// implementasi repository (memory.Ledger sekarang, Postgres via testcontainers di T1.18).
// Test memakai usecase wallet.Transfer asli — yang diuji adalah gabungan aturan usecase
// (urutan lock, cek saldo pada baris terkunci) dan jaminan isolasi repository.
package wallettest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// deadlockTimeout: batas seluruh skenario. Postgres mendeteksi deadlock setelah
// deadlock_timeout (default 1 dtk) dan menggagalkan salah satu tx; batas ini menangkap
// sisanya (hang) agar test gagal jelas, bukan menggantung sampai timeout `go test`.
const deadlockTimeout = 30 * time.Second

type transferJob struct {
	from, to domain.Wallet
	amount   domain.Money
}

// runConcurrently menjalankan semua job serentak (dilepas bersamaan lewat barrier agar
// kontensi maksimal) dan mengembalikan error per job, urut sesuai jobs.
// Fixture yang tidak mampu menjalankan len(jobs) tx serentak ditolak (RequireConcurrency).
func runConcurrently(t *testing.T, f repotest.WalletFixture, jobs []transferJob) []error {
	t.Helper()
	f.RequireConcurrency(t, len(jobs))
	svc := wallet.NewService(wallet.Deps{Wallets: f.Wallets, Tx: f.Tx})
	ctx, cancel := context.WithTimeout(context.Background(), deadlockTimeout)
	defer cancel()

	errs := make([]error, len(jobs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() {
			<-start
			_, errs[i] = svc.Transfer(ctx, wallet.TransferInput{
				FromUserID: j.from.UserID, ToWalletID: j.to.ID, Amount: j.amount, ReferenceID: uuid.Must(uuid.NewV7()),
			})
		})
	}
	close(start)

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(deadlockTimeout + 5*time.Second):
		t.Fatalf("transfer serentak tidak selesai dalam %s — kemungkinan deadlock", deadlockTimeout)
	}
	return errs
}

// RunTransferConcurrency menguji transfer serentak. factory dipanggil sekali per subtest.
func RunTransferConcurrency(t *testing.T, factory func(t *testing.T) repotest.WalletFixture) {
	balance := func(t *testing.T, f repotest.WalletFixture, w domain.Wallet) domain.Money {
		t.Helper()
		got, err := f.Wallets.GetByUserID(context.Background(), w.UserID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Balance
	}

	// N goroutine dari SATU pengirim ke beberapa penerima, saldo hanya cukup untuk sebagian.
	// Tanpa lock yang benar (lost update) jumlah sukses melebihi saldo / saldo jadi negatif.
	for _, c := range []struct {
		name         string
		start, amt   domain.Money
		n, receivers int
	}{
		{"saldo pas: 100 goroutine, cukup untuk 7", 70_000_00, 10_000_00, 100, 5},
		{"saldo bersisa: 50 goroutine, cukup untuk 9 sisa 5.00", 95_00, 10_00, 50, 3},
		{"saldo cukup untuk semua: 60 goroutine", 60_00, 1_00, 60, 4},
	} {
		t.Run("satu pengirim serentak/"+c.name, func(t *testing.T) {
			f := factory(t)
			sender := f.SeedWallet(t, c.start)
			receivers := make([]domain.Wallet, c.receivers)
			for i := range receivers {
				receivers[i] = f.SeedWallet(t, 0)
			}
			jobs := make([]transferJob, c.n)
			for i := range jobs {
				jobs[i] = transferJob{sender, receivers[i%len(receivers)], c.amt}
			}

			success := 0
			for i, err := range runConcurrently(t, f, jobs) {
				switch {
				case err == nil:
					success++
				case !errors.Is(err, domain.ErrInsufficientBalance):
					t.Errorf("job %d: err = %v; want nil atau ErrInsufficientBalance", i, err)
				}
			}

			wantSuccess := min(c.n, int(c.start/c.amt))
			if success != wantSuccess {
				t.Errorf("sukses = %d; want %d (= saldo / nominal)", success, wantSuccess)
			}
			got := balance(t, f, sender)
			if want := c.start - domain.Money(success)*c.amt; got != want || got < 0 {
				t.Errorf("saldo akhir pengirim = %s; want %s (tidak pernah negatif)", got, want)
			}
			var received domain.Money
			for _, r := range receivers {
				received += balance(t, f, r)
			}
			if received+got != c.start {
				t.Errorf("total uang = %s; want %s (tidak ada uang tercipta/hilang)", received+got, c.start)
			}

			// Ledger pengirim: tepat `success` entri transfer_out, dan balance_after membentuk
			// deret start-amt, start-2·amt, ... — bukti setiap debit membaca saldo hasil debit
			// sebelumnya (serial), bukan saldo basi yang sama.
			entries := f.LedgerOf(t, sender.ID)
			if len(entries) != success {
				t.Fatalf("entri ledger pengirim = %d; want %d", len(entries), success)
			}
			afters := make([]domain.Money, len(entries))
			for i, e := range entries {
				if e.Type != domain.TransactionTransferOut || e.Amount != c.amt {
					t.Errorf("entri %d = %+v; want transfer_out %s", i, e, c.amt)
				}
				afters[i] = e.BalanceAfter
			}
			slices.Sort(afters)
			for k := range afters {
				if want := c.start - domain.Money(len(afters)-k)*c.amt; afters[k] != want {
					t.Fatalf("balance_after terurut = %v; elemen %d want %s", afters, k, want)
				}
			}
		})
	}

	// A→B dan B→A serentak: tanpa urutan lock kanonik, dua tx saling menunggu (deadlock).
	// Juga cincin A→B→C→A — siklus tiga arah dengan pola yang sama.
	for _, c := range []struct {
		name  string
		edges [][2]int // indeks wallet [from, to]
	}{
		{"A→B dan B→A", [][2]int{{0, 1}, {1, 0}}},
		{"cincin A→B→C→A", [][2]int{{0, 1}, {1, 2}, {2, 0}}},
	} {
		t.Run("arah berlawanan tanpa deadlock/"+c.name, func(t *testing.T) {
			const perEdge, start = 40, 1_000_00
			f := factory(t)
			ws := make([]domain.Wallet, 3)
			for i := range ws {
				ws[i] = f.SeedWallet(t, start)
			}
			var jobs []transferJob
			for range perEdge {
				for k, e := range c.edges {
					// nominal berbeda per arah agar saldo akhir tidak kebetulan sama dengan awal
					jobs = append(jobs, transferJob{ws[e[0]], ws[e[1]], domain.Money(1_00 * (k + 1))})
				}
			}
			for i, err := range runConcurrently(t, f, jobs) {
				if err != nil {
					t.Errorf("job %d (%s→%s): %v; want sukses (saldo cukup, tidak boleh deadlock)", i, jobs[i].from.ID, jobs[i].to.ID, err)
				}
			}

			want := []domain.Money{start, start, start}
			for k, e := range c.edges {
				amt := domain.Money(perEdge * 1_00 * (k + 1))
				want[e[0]] -= amt
				want[e[1]] += amt
			}
			for i, w := range ws {
				if got := balance(t, f, w); got != want[i] {
					t.Errorf("saldo wallet %d = %s; want %s", i, got, want[i])
				}
			}
		})
	}

	// Saldo tipis dua arah: A dan B saling transfer seluruh saldo yang hanya cukup sekali.
	// Banyak yang gagal, tapi saldo tidak pernah negatif dan total uang tetap.
	t.Run("saldo tipis dua arah: total tetap, tidak negatif", func(t *testing.T) {
		f := factory(t)
		a, b := f.SeedWallet(t, 5_00), f.SeedWallet(t, 0)
		var jobs []transferJob
		for range 50 {
			jobs = append(jobs, transferJob{a, b, 5_00}, transferJob{b, a, 5_00})
		}
		success := 0
		for i, err := range runConcurrently(t, f, jobs) {
			switch {
			case err == nil:
				success++
			case !errors.Is(err, domain.ErrInsufficientBalance):
				t.Errorf("job %d: %v; want nil atau ErrInsufficientBalance", i, err)
			}
		}
		ga, gb := balance(t, f, a), balance(t, f, b)
		if ga < 0 || gb < 0 || ga+gb != 5_00 {
			t.Errorf("saldo a=%s b=%s; want keduanya ≥ 0 dan total 5.00", ga, gb)
		}
		if success == 0 {
			t.Error("tidak ada transfer yang sukses; want ≥ 1")
		}
		if n := len(f.LedgerOf(t, a.ID)) + len(f.LedgerOf(t, b.ID)); n != 2*success {
			t.Errorf("entri ledger = %d; want %d (2 per transfer sukses)", n, 2*success)
		}
	})
}
