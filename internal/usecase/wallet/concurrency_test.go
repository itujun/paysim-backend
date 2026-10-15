package wallet_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet/wallettest"
)

// memoryFixture: Ledger in-memory. Versi Postgres (lock baris asli, deteksi deadlock asli)
// menyusul di T1.18 dengan fixture testcontainers untuk suite yang sama.
func memoryFixture(*testing.T) repotest.WalletFixture {
	l := memory.NewLedger()
	return repotest.WalletFixture{
		Tx:      l,
		Wallets: l,
		SeedWallet: func(_ *testing.T, balance domain.Money) domain.Wallet {
			return l.AddWallet(uuid.Must(uuid.NewV7()), balance)
		},
		LedgerOf: func(_ *testing.T, walletID uuid.UUID) []domain.Transaction {
			return l.EntriesOf(walletID)
		},
		SetOwnerActive: func(_ *testing.T, w domain.Wallet, active bool) {
			l.SetOwnerActive(w.UserID, active)
		},
	}
}

func TestTransfer_Concurrency_Memory(t *testing.T) {
	wallettest.RunTransferConcurrency(t, memoryFixture)
}

func TestSimulatedTopup_Concurrency_Memory(t *testing.T) {
	wallettest.RunSimulatedTopupConcurrency(t, memoryFixture)
}
