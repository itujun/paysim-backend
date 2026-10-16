package wallet_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet/wallettest"
)

// memoryFixture: Ledger in-memory. Versi Postgres (lock baris asli, deteksi deadlock asli) ada di
// internal/repository/postgres (integration_test.go) untuk suite yang sama.
func memoryFixture(*testing.T) repotest.WalletFixture {
	l := memory.NewLedger()
	return repotest.WalletFixture{
		Tx:           l,
		Wallets:      l,
		Transactions: l,
		Topups:       l.Topups(),
		SeedWallet: func(_ *testing.T, balance domain.Money) domain.Wallet {
			return l.AddWallet(uuid.Must(uuid.NewV7()), balance)
		},
		LedgerOf: func(_ *testing.T, walletID uuid.UUID) []domain.Transaction {
			return l.EntriesOf(walletID)
		},
		SetOwnerActive: func(_ *testing.T, w domain.Wallet, active bool) {
			l.SetOwnerActive(w.UserID, active)
		},
		TopupsOf: func(_ *testing.T, walletID uuid.UUID) []domain.Topup {
			return slices.DeleteFunc(l.Topups().All(), func(t domain.Topup) bool { return t.WalletID != walletID })
		},
		SetCreatedAt: func(_ *testing.T, entryID uuid.UUID, at time.Time) {
			l.SetCreatedAt(entryID, at)
		},
	}
}

func TestTransfer_Concurrency_Memory(t *testing.T) {
	wallettest.RunTransferConcurrency(t, memoryFixture)
}

func TestTopupSuite_Memory(t *testing.T) {
	wallettest.RunTopupSuite(t, memoryFixture)
}

func TestHistorySuite_Memory(t *testing.T) {
	wallettest.RunHistorySuite(t, memoryFixture)
}

func TestIdempotencySuite_Memory(t *testing.T) {
	wallettest.RunIdempotencySuite(t, memoryFixture)
}
