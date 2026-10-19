package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// refundTxRepo sengaja tidak diekspor: refund hanya ditulis di dalam tx yang mengunci invoice.
type refundTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.RefundTxRepository = refundTxRepo{}

func (r refundTxRepo) Insert(ctx context.Context, f domain.Refund) error {
	p := sqlcgen.InsertRefundParams{
		ID: f.ID, PaymentRequestID: f.PaymentRequestID, MerchantID: f.MerchantID, Amount: fromMoney(f.Amount),
		Status: string(f.Status), Reason: optionalText(f.Reason), ReferenceID: f.ReferenceID, ProcessedAt: f.ProcessedAt,
	}
	if f.FailureCode != nil {
		p.FailureCode = pgtype.Text{String: string(*f.FailureCode), Valid: true}
	}
	if err := r.q.InsertRefund(ctx, p); err != nil {
		return fmt.Errorf("postgres: insert refund: %w", err)
	}
	return nil
}

func (r refundTxRepo) FindByReference(ctx context.Context, ref uuid.UUID) (domain.Refund, error) {
	row, err := r.q.GetRefundByReference(ctx, ref)
	if err != nil {
		return domain.Refund{}, fmt.Errorf("postgres: refund reference %s: %w", ref, notFound(err))
	}
	amount, err := toMoney(row.Amount)
	if err != nil {
		return domain.Refund{}, fmt.Errorf("postgres: refund %s amount: %w", row.ID, err)
	}
	f := domain.Refund{
		ID: row.ID, PaymentRequestID: row.PaymentRequestID, MerchantID: row.MerchantID, Amount: amount,
		Status: domain.RefundStatus(row.Status), ReferenceID: row.ReferenceID, ProcessedAt: row.ProcessedAt,
	}
	if row.Reason.Valid {
		f.Reason = &row.Reason.String
	}
	if row.FailureCode.Valid {
		f.FailureCode = new(domain.RefundFailureCode(row.FailureCode.String))
	}
	return f, nil
}
