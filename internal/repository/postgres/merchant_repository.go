package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// MerchantRepository membaca merchant beserta status pemiliknya (JOIN users) di luar tx saldo.
type MerchantRepository struct {
	q *sqlcgen.Queries
}

var _ domain.MerchantReader = MerchantRepository{}

func NewMerchantRepository(pool *pgxpool.Pool) MerchantRepository {
	return MerchantRepository{q: sqlcgen.New(pool)}
}

func (r MerchantRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (domain.Merchant, error) {
	row, err := r.q.GetMerchantByUserID(ctx, userID)
	if err != nil {
		return domain.Merchant{}, fmt.Errorf("postgres: get merchant by user %s: %w", userID, notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

func (r MerchantRepository) GetByAPIKeyHash(ctx context.Context, hash string) (domain.Merchant, error) {
	row, err := r.q.GetMerchantByAPIKeyHash(ctx, hash)
	if err != nil {
		// Hash tidak ikut pesan error: walau bukan API key mentah, tidak perlu ada di log.
		return domain.Merchant{}, fmt.Errorf("postgres: get merchant by api key: %w", notFound(err))
	}
	return merchantWithOwner(row.Merchant, row.OwnerActive)
}

func merchantWithOwner(row sqlcgen.Merchant, active bool) (domain.Merchant, error) {
	m, err := toDomainMerchant(row)
	m.OwnerActive = active
	return m, err
}
