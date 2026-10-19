package payment_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/payment/paymenttest"
)

func memoryFixture(*testing.T) paymenttest.Fixture {
	l := memory.NewLedger()
	return paymenttest.Fixture{
		Wallet: repotest.WalletFixture{
			Tx: l, Wallets: l, Transactions: l,
			SeedWallet: func(_ *testing.T, balance domain.Money) domain.Wallet {
				return l.AddWallet(uuid.Must(uuid.NewV7()), balance)
			},
			LedgerOf: func(_ *testing.T, walletID uuid.UUID) []domain.Transaction { return l.EntriesOf(walletID) },
		},
		Payment: repotest.PaymentFixture{
			Users: memory.NewUserRepository(l), Merchants: l.Merchants(), Payments: l.PaymentRequests(),
		},
		MerchantLedger:   func(_ *testing.T, id uuid.UUID) []domain.Transaction { return l.EntriesOfMerchant(id) },
		EntriesOfPayment: func(_ *testing.T, id uuid.UUID) []domain.Transaction { return l.EntriesOfPayment(id) },
	}
}

func TestCheckoutSuite_Memory(t *testing.T) { paymenttest.RunCheckoutSuite(t, memoryFixture) }

func TestRefundSuite_Memory(t *testing.T) { paymenttest.RunRefundSuite(t, memoryFixture) }
