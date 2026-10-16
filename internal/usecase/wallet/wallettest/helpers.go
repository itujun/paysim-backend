package wallettest

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// deadlockTimeout: batas seluruh skenario. Postgres mendeteksi deadlock setelah
// deadlock_timeout (default 1 dtk) dan menggagalkan salah satu tx; batas ini menangkap
// sisanya (hang) agar test gagal jelas, bukan menggantung sampai timeout `go test`.
const deadlockTimeout = 30 * time.Second

// newService: usecase wallet asli di atas repository fixture, gateway tiruan.
func newService(f repotest.WalletFixture) *wallet.Service {
	return wallet.NewService(wallet.Deps{
		Wallets: f.Wallets, Transactions: f.Transactions, Tx: f.Tx, Topups: f.Topups, Gateway: stubGateway{},
	})
}

// runParallel menjalankan fn(i) untuk i ∈ [0, n) serentak — dilepas bersamaan lewat barrier agar
// kontensi maksimal — dan mengembalikan error per i. Fixture yang tidak mampu menjalankan n tx
// serentak ditolak (RequireConcurrency); tidak selesai dalam batas waktu = kemungkinan deadlock.
func runParallel(t *testing.T, f repotest.WalletFixture, n int, fn func(ctx context.Context, i int) error) []error {
	t.Helper()
	f.RequireConcurrency(t, n)
	ctx, cancel := context.WithTimeout(context.Background(), deadlockTimeout)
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
	case <-time.After(deadlockTimeout + 5*time.Second):
		t.Fatalf("%d operasi serentak tidak selesai dalam %s — kemungkinan deadlock", n, deadlockTimeout)
	}
	return errs
}

func balanceOf(t *testing.T, f repotest.WalletFixture, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := f.Wallets.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

// assertLedgerChain: entri ledger (urut created_at, id — urutan riwayat) membentuk rantai
// balance_after[i] = balance_after[i-1] ± amount[i] dari saldo awal start. Bukti setiap mutasi
// membaca saldo hasil mutasi sebelumnya (serial) DAN created_at mengikuti urutan itu.
func assertLedgerChain(t *testing.T, entries []domain.Transaction, start domain.Money) {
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

// stubGateway: CreatePayment selalu sukses; ParseNotification membaca body sebagai JSON
// domain.TopupNotification apa adanya (verifikasi signature asli diuji di external/midtrans).
// Tanpa state — aman dipakai banyak goroutine.
type stubGateway struct{}

func (stubGateway) CreatePayment(_ context.Context, req domain.GatewayPaymentRequest) (domain.GatewayPayment, error) {
	return domain.GatewayPayment{Token: "tok-" + req.OrderID, RedirectURL: "https://pay.test/" + req.OrderID}, nil
}

func (stubGateway) ParseNotification(body []byte) (domain.TopupNotification, error) {
	var n domain.TopupNotification
	err := json.Unmarshal(body, &n)
	return n, err
}

// notification: body notifikasi gateway untuk top-up tp.
func notification(tp domain.Topup, status domain.TopupStatus, gatewayStatus string) []byte {
	b, _ := json.Marshal(domain.TopupNotification{OrderID: tp.OrderID, Amount: tp.Amount, Status: status, GatewayStatus: gatewayStatus})
	return b
}
