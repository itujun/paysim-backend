package memory_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestLedger_WalletContract(t *testing.T) {
	repotest.RunWalletRepoContract(t, func(*testing.T) repotest.WalletFixture {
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
		}
	})
}
