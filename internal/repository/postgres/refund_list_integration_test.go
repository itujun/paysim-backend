//go:build integration

package postgres_test

import (
	"testing"

	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestRefundListContract_Postgres(t *testing.T) {
	repotest.RunRefundListContract(t, func(*testing.T) repotest.RefundListFixture {
		return repotest.RefundListFixture{Tx: postgres.NewTxManager(pool), Refunds: postgres.NewRefundRepository(pool),
			Payment: repotest.PaymentFixture{
				Users: postgres.NewUserRepository(pool), Merchants: postgres.NewMerchantRepository(pool),
				Payments: postgres.NewPaymentRequestRepository(pool), Settings: postgres.NewMerchantRepository(pool),
			}}
	})
}
