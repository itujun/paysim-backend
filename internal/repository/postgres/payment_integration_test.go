//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestPaymentRepoContract_Postgres(t *testing.T) {
	repotest.RunPaymentRepoContract(t, func(*testing.T) repotest.PaymentFixture {
		return repotest.PaymentFixture{
			Users:     postgres.NewUserRepository(pool),
			Merchants: postgres.NewMerchantRepository(pool),
			Payments:  postgres.NewPaymentRequestRepository(pool),
			SetOwnerActive: func(t *testing.T, userID uuid.UUID, active bool) {
				t.Helper()
				if _, err := pool.Exec(context.Background(), `UPDATE users SET is_active = $1 WHERE id = $2`, active, userID); err != nil {
					t.Fatal(err)
				}
			},
		}
	})
}
