package postgres

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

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

func (r transactionTxRepo) FindByReference(ctx context.Context, walletID uuid.UUID, typ domain.TransactionType, ref uuid.UUID) (domain.Transaction, error) {
	row, err := r.q.GetWalletTransactionByReference(ctx, sqlcgen.GetWalletTransactionByReferenceParams{
		ReferenceID: &ref, WalletID: &walletID, Type: string(typ),
	})
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: find transaction by reference %s: %w", ref, notFound(err))
	}
	return toDomainTransaction(row)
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

// TransactionReader: riwayat ledger di luar transaksi (baca saja, tanpa lock).
type TransactionReader struct {
	q *sqlcgen.Queries
}

var _ domain.TransactionReader = TransactionReader{}

func NewTransactionReader(pool *pgxpool.Pool) TransactionReader {
	return TransactionReader{q: sqlcgen.New(pool)}
}

func (r TransactionReader) ListByWallet(ctx context.Context, walletID uuid.UUID, f domain.TransactionFilter) ([]domain.WalletTransaction, error) {
	if f.Limit <= 0 || f.Limit > math.MaxInt32 {
		return nil, fmt.Errorf("postgres: list transactions: limit %d di luar rentang", f.Limit)
	}
	arg := sqlcgen.ListWalletTransactionsParams{
		WalletID: &walletID,
		Types:    make([]string, len(f.Types)),
		FromTime: f.From,
		ToTime:   f.To,
		RowLimit: int32(f.Limit), //nolint:gosec // G115: rentang dicek di atas
	}
	for i, t := range f.Types {
		arg.Types[i] = string(t)
	}
	if f.After != nil {
		arg.CursorAt, arg.CursorID = &f.After.CreatedAt, f.After.ID
	}
	rows, err := r.q.ListWalletTransactions(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("postgres: list transactions: %w", err)
	}
	out := make([]domain.WalletTransaction, len(rows))
	for i, row := range rows {
		t, err := toDomainTransaction(row.Transaction)
		if err != nil {
			return nil, err
		}
		out[i] = domain.WalletTransaction{Transaction: t, CounterpartyWalletID: row.CounterpartyWalletID}
	}
	return out, nil
}

func toDomainTransaction(r sqlcgen.Transaction) (domain.Transaction, error) {
	amount, err := toMoney(r.Amount)
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: transaction %s amount: %w", r.ID, err)
	}
	balance, err := toMoney(r.BalanceAfter)
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: transaction %s balance_after: %w", r.ID, err)
	}
	return domain.Transaction{
		ID:               r.ID,
		WalletID:         r.WalletID,
		MerchantID:       r.MerchantID,
		PaymentRequestID: r.PaymentRequestID,
		Type:             domain.TransactionType(r.Type),
		Amount:           amount,
		BalanceAfter:     balance,
		ReferenceID:      r.ReferenceID,
		CreatedAt:        r.CreatedAt,
	}, nil
}

func (r transactionTxRepo) FindByPaymentRequest(ctx context.Context, paymentRequestID uuid.UUID, typ domain.TransactionType) (domain.Transaction, error) {
	row, err := r.q.GetTransactionByPaymentRequest(ctx, sqlcgen.GetTransactionByPaymentRequestParams{
		PaymentRequestID: &paymentRequestID, Type: string(typ),
	})
	if err != nil {
		return domain.Transaction{}, fmt.Errorf("postgres: find %s transaction of payment request %s: %w", typ, paymentRequestID, notFound(err))
	}
	return toDomainTransaction(row)
}
