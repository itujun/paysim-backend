//go:build integration

package postgres_test

import (
	"testing"

	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestAccountRepoContract_Postgres(t *testing.T) {
	repotest.RunAccountRepoContract(t, func(*testing.T) repotest.AccountFixture {
		users := postgres.NewUserRepository(pool)
		return repotest.AccountFixture{Users: users, Accounts: users, RefreshTokens: postgres.NewRefreshTokenRepository(pool)}
	})
}
