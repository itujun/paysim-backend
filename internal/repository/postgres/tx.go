package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// TxManager mengimplementasikan domain.TxManager: usecase menyusun operasi saldo dari
// primitif repository yang semuanya terikat ke satu pgx.Tx.
type TxManager struct {
	pool *pgxpool.Pool
}

var _ domain.TxManager = (*TxManager)(nil)

func NewTxManager(pool *pgxpool.Pool) *TxManager {
	return &TxManager{pool: pool}
}

func (m *TxManager) WithinTx(ctx context.Context, fn func(ctx context.Context, r domain.Repos) error) error {
	return withTx(ctx, m.pool, func(q *sqlcgen.Queries) error {
		return fn(ctx, domain.Repos{
			Wallets:      walletTxRepo{WalletReader{q: q}},
			Transactions: transactionTxRepo{q: q},
			Topups:       topupTxRepo{q: q},
			Payments:     paymentTxRepo{q: q},
			Merchants:    merchantTxRepo{q: q},
			Webhooks:     webhookTxRepo{q: q},
			Refunds:      refundTxRepo{q: q},
		})
	})
}

// withTx menjalankan fn di dalam satu transaksi: commit jika fn sukses, rollback jika error/panic
// (rollback di-defer, sehingga panic tetap diteruskan setelah tx dibatalkan).
// Semua query di fn wajib memakai q (sudah terikat ke tx), bukan pool.
// COMMIT adalah langkah terakhir — tidak ada I/O sesudahnya yang bisa gagal setelah data tersimpan.
func withTx(ctx context.Context, pool *pgxpool.Pool, fn func(q *sqlcgen.Queries) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("postgres: begin tx: %w", err)
	}
	// Rollback setelah Commit sukses adalah no-op (ErrTxClosed), jadi aman di-defer.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(sqlcgen.New(pool).WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("postgres: commit tx: %w", err)
	}
	return nil
}
