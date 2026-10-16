package wallettest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// RunSimulatedTopupConcurrency: N top-up simulasi serentak ke wallet yang sama memakai usecase
// SimulateTopup asli. Setiap tx menyisipkan baris topups lalu mengunci wallet yang sama — semua
// harus sukses tanpa deadlock, saldo akhir = N × nominal, N entri ledger topup_simulated dengan
// balance_after berupa deret (bukti credit serial dari baris terkunci, bukan saldo basi).
func RunSimulatedTopupConcurrency(t *testing.T, factory func(t *testing.T) repotest.WalletFixture) {
	const (
		n      = 20
		amount = domain.Money(50_000_00)
	)
	f := factory(t)
	f.RequireConcurrency(t, n)
	svc := wallet.NewService(wallet.Deps{Wallets: f.Wallets, Tx: f.Tx})
	w := f.SeedWallet(t, 0)

	ctx, cancel := context.WithTimeout(context.Background(), deadlockTimeout)
	defer cancel()
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			_, errs[i] = svc.SimulateTopup(ctx, wallet.TopupInput{UserID: w.UserID, Amount: amount})
		})
	}
	close(start)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(deadlockTimeout + 5*time.Second):
		t.Fatalf("top-up simulasi serentak tidak selesai dalam %s — kemungkinan deadlock", deadlockTimeout)
	}

	for i, err := range errs {
		if err != nil {
			t.Errorf("top-up #%d: %v", i, err)
		}
	}
	got, err := f.Wallets.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Balance != n*amount {
		t.Errorf("saldo = %s; want %s", got.Balance, n*amount)
	}
	entries := f.LedgerOf(t, w.ID)
	if len(entries) != n {
		t.Fatalf("entri ledger = %d; want %d", len(entries), n)
	}
	seen := map[domain.Money]bool{}
	for _, en := range entries {
		if en.Type != domain.TransactionTopupSimulated || en.ReferenceID == nil {
			t.Errorf("entri = %+v; want topup_simulated dengan reference_id", en)
		}
		seen[en.BalanceAfter] = true
	}
	for k := domain.Money(1); k <= n; k++ {
		if !seen[k*amount] {
			t.Errorf("balance_after %s tidak ada — credit tidak serial", k*amount)
		}
	}
}
