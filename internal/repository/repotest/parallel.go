package repotest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

// DeadlockTimeout: batas seluruh skenario konkurensi. Postgres mendeteksi deadlock setelah
// deadlock_timeout (default 1 dtk) dan menggagalkan salah satu tx; batas ini menangkap sisanya
// (hang) agar test gagal jelas, bukan menggantung sampai timeout `go test`.
const DeadlockTimeout = 30 * time.Second

// RunParallel menjalankan fn(i) untuk i ∈ [0, n) serentak — dilepas bersamaan lewat barrier agar
// kontensi maksimal — dan mengembalikan error per i. Fixture yang tidak mampu menjalankan n tx
// serentak ditolak (RequireConcurrency); tidak selesai dalam batas waktu = kemungkinan deadlock.
func RunParallel(t *testing.T, f WalletFixture, n int, fn func(ctx context.Context, i int) error) []error {
	t.Helper()
	f.RequireConcurrency(t, n)
	ctx, cancel := context.WithTimeout(context.Background(), DeadlockTimeout)
	defer cancel()

	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = fn(ctx, i)
		})
	}
	close(start)

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(DeadlockTimeout + 5*time.Second):
		t.Fatalf("%d operasi serentak tidak selesai dalam %s — kemungkinan deadlock", n, DeadlockTimeout)
	}
	return errs
}

// AssertLedgerChain: entri ledger (urut created_at, id — urutan riwayat) membentuk rantai
// balance_after[i] = balance_after[i-1] ± amount[i] dari saldo awal start. Bukti setiap mutasi
// membaca saldo hasil mutasi sebelumnya (serial) DAN created_at mengikuti urutan itu.
func AssertLedgerChain(t *testing.T, entries []domain.Transaction, start domain.Money) {
	t.Helper()
	prev := start
	for i, e := range entries {
		want := prev + e.Amount
		if e.Type.Direction() == domain.DirectionDebit {
			want = prev - e.Amount
		}
		if e.BalanceAfter != want {
			t.Fatalf("entri #%d (%s %s) balance_after = %s; want %s — mutasi tidak serial atau created_at tidak mengikuti urutan lock",
				i, e.Type, e.Amount, e.BalanceAfter, want)
		}
		prev = e.BalanceAfter
	}
}
