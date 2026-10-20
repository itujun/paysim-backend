//go:build integration

package postgres_test

import (
	"testing"

	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestAdminRepoContract_Postgres(t *testing.T) {
	repotest.RunAdminRepoContract(t, func(*testing.T) repotest.AdminFixture {
		return repotest.AdminFixture{Admin: postgres.NewAdminRepository(pool), Webhook: repotest.WebhookFixture{
			Tx: postgres.NewTxManager(pool), Delivery: postgres.NewWebhookDeliveryRepository(pool),
			Payment: repotest.PaymentFixture{
				Users: postgres.NewUserRepository(pool), Merchants: postgres.NewMerchantRepository(pool),
				Payments: postgres.NewPaymentRequestRepository(pool), Settings: postgres.NewMerchantRepository(pool),
			},
		}}
	})
}
