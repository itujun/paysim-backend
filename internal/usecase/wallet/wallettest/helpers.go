package wallettest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// newService: usecase wallet asli di atas repository fixture, gateway tiruan.
func newService(f repotest.WalletFixture) *wallet.Service {
	return wallet.NewService(wallet.Deps{
		Wallets: f.Wallets, Transactions: f.Transactions, Tx: f.Tx, Topups: f.Topups, Gateway: stubGateway{},
	})
}

// runParallel & assertLedgerChain: dipakai bersama suite payment (repotest).
func runParallel(t *testing.T, f repotest.WalletFixture, n int, fn func(ctx context.Context, i int) error) []error {
	t.Helper()
	return repotest.RunParallel(t, f, n, fn)
}

func balanceOf(t *testing.T, f repotest.WalletFixture, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := f.Wallets.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func assertLedgerChain(t *testing.T, entries []domain.Transaction, start domain.Money) {
	t.Helper()
	repotest.AssertLedgerChain(t, entries, start)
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
