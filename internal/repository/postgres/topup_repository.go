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
	return createTopup(ctx, r.q, t)
}

func createTopup(ctx context.Context, q *sqlcgen.Queries, t domain.Topup) error {
	err := q.CreateTopup(ctx, sqlcgen.CreateTopupParams{
		ID:        t.ID,
		WalletID:  t.WalletID,
		OrderID:   t.OrderID,
		Amount:    fromMoney(t.Amount),
		Status:    string(t.Status),
		Source:    string(t.Source),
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

func (r TopupRepository) GetForUser(ctx context.Context, id, userID uuid.UUID) (domain.Topup, error) {
	row, err := r.q.GetTopupForUser(ctx, sqlcgen.GetTopupForUserParams{ID: id, UserID: userID})
	if err != nil {
		return domain.Topup{}, fmt.Errorf("postgres: get topup %s: %w", id, notFound(err))
	}
	return toDomainTopup(row)
}

// topupTxRepo sengaja tidak diekspor: hanya dibuat TxManager dengan q yang terikat ke tx,
// sehingga lock baris top-up tidak bisa diambil di luar transaksi.
type topupTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.TopupTxRepository = topupTxRepo{}

func (r topupTxRepo) Create(ctx context.Context, t domain.Topup) error {
	return createTopup(ctx, r.q, t)
}

func (r topupTxRepo) LockByOrderID(ctx context.Context, orderID string) (domain.Topup, error) {
	row, err := r.q.LockTopupByOrderID(ctx, orderID)
	if err != nil {
		return domain.Topup{}, fmt.Errorf("postgres: lock topup %q: %w", orderID, notFound(err))
	}
	return toDomainTopup(row)
}

func (r topupTxRepo) UpdateStatus(ctx context.Context, t domain.Topup) error {
	n, err := r.q.UpdateTopupStatus(ctx, sqlcgen.UpdateTopupStatusParams{
		ID: t.ID, Status: string(t.Status), SettledAt: t.SettledAt, UpdatedAt: t.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("postgres: update topup status: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: update topup status %s: %w", t.ID, domain.ErrNotFound)
	}
	return nil
}

func toDomainTopup(r sqlcgen.Topup) (domain.Topup, error) {
	amount, err := toMoney(r.Amount)
	if err != nil {
		return domain.Topup{}, fmt.Errorf("postgres: topup %s amount: %w", r.ID, err)
	}
	t := domain.Topup{
		ID:        r.ID,
		WalletID:  r.WalletID,
		OrderID:   r.OrderID,
		Amount:    amount,
		Status:    domain.TopupStatus(r.Status),
		Source:    domain.TopupSource(r.Source),
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		SettledAt: r.SettledAt,
	}
	if r.SnapToken.Valid {
		t.SnapToken = &r.SnapToken.String
	}
	if r.RedirectUrl.Valid {
		t.RedirectURL = &r.RedirectUrl.String
	}
	return t, nil
}
