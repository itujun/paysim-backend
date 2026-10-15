package postgres

import (
	"context"
	"fmt"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// transactionTxRepo hanya dibuat TxManager: entri ledger selalu ditulis dalam transaksi
// yang sama dengan perubahan saldonya.
type transactionTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.TransactionRepository = transactionTxRepo{}

func (r transactionTxRepo) Insert(ctx context.Context, t domain.Transaction) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if err := r.q.InsertTransaction(ctx, toInsertTransactionParams(t)); err != nil {
		return fmt.Errorf("postgres: insert transaction: %w", err)
	}
	return nil
}

func toInsertTransactionParams(t domain.Transaction) sqlcgen.InsertTransactionParams {
	return sqlcgen.InsertTransactionParams{
		WalletID:         t.WalletID,
		MerchantID:       t.MerchantID,
		PaymentRequestID: t.PaymentRequestID,
		Type:             string(t.Type),
		Amount:           fromMoney(t.Amount),
		BalanceAfter:     fromMoney(t.BalanceAfter),
		ReferenceID:      t.ReferenceID,
	}
}
