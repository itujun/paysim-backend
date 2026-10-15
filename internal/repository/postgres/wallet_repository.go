package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// WalletReader: operasi wallet di luar transaksi (baca saja, tanpa lock).
type WalletReader struct {
	q *sqlcgen.Queries
}

var _ domain.WalletReader = WalletReader{}

func NewWalletReader(pool *pgxpool.Pool) WalletReader {
	return WalletReader{q: sqlcgen.New(pool)}
}

func (r WalletReader) GetByUserID(ctx context.Context, userID uuid.UUID) (domain.Wallet, error) {
	row, err := r.q.GetWalletByUserID(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Wallet{}, domain.ErrWalletNotFound
	}
	if err != nil {
		return domain.Wallet{}, fmt.Errorf("postgres: get wallet by user: %w", err)
	}
	return toDomainWallet(row.Wallet, row.OwnerActive)
}

// walletTxRepo sengaja tidak diekspor: hanya dibuat TxManager dengan q yang terikat ke tx,
// sehingga LockByIDs & UpdateBalance tidak bisa dipanggil di luar transaksi.
type walletTxRepo struct {
	WalletReader
}

var _ domain.WalletRepository = walletTxRepo{}

func (r walletTxRepo) LockByIDs(ctx context.Context, ids ...uuid.UUID) ([]domain.Wallet, error) {
	ids = domain.LockOrder(ids...)
	if len(ids) == 0 {
		return []domain.Wallet{}, nil
	}
	rows, err := r.q.LockWalletsByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("postgres: lock wallets: %w", err)
	}
	if len(rows) != len(ids) {
		return nil, domain.ErrWalletNotFound
	}
	wallets := make([]domain.Wallet, len(rows))
	for i, row := range rows {
		if wallets[i], err = toDomainWallet(row.Wallet, row.OwnerActive); err != nil {
			return nil, err
		}
	}
	return wallets, nil
}

func (r walletTxRepo) UpdateBalance(ctx context.Context, id uuid.UUID, newBalance domain.Money) error {
	n, err := r.q.UpdateWalletBalance(ctx, sqlcgen.UpdateWalletBalanceParams{ID: id, Balance: fromMoney(newBalance)})
	if err != nil {
		return fmt.Errorf("postgres: update wallet balance: %w", err)
	}
	if n == 0 {
		return domain.ErrWalletNotFound
	}
	return nil
}

func toDomainWallet(r sqlcgen.Wallet, ownerActive bool) (domain.Wallet, error) {
	balance, err := toMoney(r.Balance)
	if err != nil {
		return domain.Wallet{}, fmt.Errorf("postgres: wallet %s balance: %w", r.ID, err)
	}
	return domain.Wallet{
		ID:          r.ID,
		UserID:      r.UserID,
		Balance:     balance,
		OwnerActive: ownerActive,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}, nil
}
