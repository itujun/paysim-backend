package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// withTx menjalankan fn di dalam satu transaksi: commit jika fn sukses, rollback jika error/panic.
// Semua query di fn wajib memakai q (sudah terikat ke tx), bukan pool.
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
