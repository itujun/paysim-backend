package memory_test

import (
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestIdempotencyStoreContract_Memory(t *testing.T) {
	repotest.RunIdempotencyStoreContract(t, func(*testing.T) domain.IdempotencyStore {
		return memory.NewIdempotencyStore(nil)
	})
}
