package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// TopupRepository: operasi top-up di luar transaksi saldo (satu statement atomik per method).
type TopupRepository struct {
	q *sqlcgen.Queries
}

var _ domain.TopupRepository = TopupRepository{}

func NewTopupRepository(pool *pgxpool.Pool) TopupRepository {
	return TopupRepository{q: sqlcgen.New(pool)}
}

func (r TopupRepository) Create(ctx context.Context, t domain.Topup) error {
	err := r.q.CreateTopup(ctx, sqlcgen.CreateTopupParams{
		ID:        t.ID,
		WalletID:  t.WalletID,
		OrderID:   t.OrderID,
		Amount:    fromMoney(t.Amount),
		Status:    string(t.Status),
		CreatedAt: t.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("postgres: create topup: %w", err)
	}
	return nil
}

func (r TopupRepository) AttachPayment(ctx context.Context, id uuid.UUID, p domain.GatewayPayment) error {
	n, err := r.q.AttachTopupPayment(ctx, sqlcgen.AttachTopupPaymentParams{ID: id, SnapToken: p.Token, RedirectUrl: p.RedirectURL})
	if err != nil {
		return fmt.Errorf("postgres: attach topup payment: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: attach topup payment %s: %w", id, domain.ErrNotFound)
	}
	return nil
}

func (r TopupRepository) MarkFailed(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.MarkTopupFailed(ctx, id)
	if err != nil {
		return fmt.Errorf("postgres: mark topup failed: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: mark topup failed %s: %w", id, domain.ErrNotFound)
	}
	return nil
}
