package postgres

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// PaymentRequestRepository: operasi invoice di luar transaksi saldo.
type PaymentRequestRepository struct {
	q *sqlcgen.Queries
}

var _ domain.PaymentRequestRepository = PaymentRequestRepository{}

func NewPaymentRequestRepository(pool *pgxpool.Pool) PaymentRequestRepository {
	return PaymentRequestRepository{q: sqlcgen.New(pool)}
}

func (r PaymentRequestRepository) Create(ctx context.Context, p domain.PaymentRequest) error {
	err := r.q.CreatePaymentRequest(ctx, sqlcgen.CreatePaymentRequestParams{
		ID:          p.ID,
		MerchantID:  p.MerchantID,
		Amount:      fromMoney(p.Amount),
		Description: optionalText(p.Description),
		CallbackUrl: p.CallbackURL,
		Status:      string(p.Status),
		ExpiresAt:   p.ExpiresAt,
		CreatedAt:   p.CreatedAt,
	})
	if isFKViolation(err, constraintPaymentRequestsMerchant) {
		return fmt.Errorf("postgres: create payment request merchant %s: %w", p.MerchantID, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("postgres: create payment request: %w", err)
	}
	return nil
}

// optionalText: nil → NULL (description tanpa isi tidak disimpan sebagai string kosong).
func optionalText(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func (r PaymentRequestRepository) GetByID(ctx context.Context, id uuid.UUID) (domain.PaymentRequest, error) {
	row, err := r.q.GetPaymentRequest(ctx, id)
	if err != nil {
		return domain.PaymentRequest{}, fmt.Errorf("postgres: get payment request %s: %w", id, notFound(err))
	}
	return toDomainPaymentRequest(row)
}

func toDomainPaymentRequest(r sqlcgen.PaymentRequest) (domain.PaymentRequest, error) {
	amount, err := toMoney(r.Amount)
	if err != nil {
		return domain.PaymentRequest{}, fmt.Errorf("postgres: payment request %s amount: %w", r.ID, err)
	}
	p := domain.PaymentRequest{
		ID:           r.ID,
		MerchantID:   r.MerchantID,
		Amount:       amount,
		CallbackURL:  r.CallbackUrl,
		Status:       domain.PaymentStatus(r.Status),
		PaidByUserID: r.PaidByUserID,
		ExpiresAt:    r.ExpiresAt,
		PaidAt:       r.PaidAt,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
	}
	if r.Description.Valid {
		p.Description = &r.Description.String
	}
	return p, nil
}

func (r PaymentRequestRepository) ExpireDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > math.MaxInt32 {
		return 0, fmt.Errorf("postgres: expire due: limit %d di luar rentang", limit)
	}
	n, err := r.q.ExpireDuePaymentRequests(ctx, sqlcgen.ExpireDuePaymentRequestsParams{Now: now, Batch: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("postgres: expire due payment requests: %w", err)
	}
	return int(n), nil
}

// paymentTxRepo sengaja tidak diekspor: lock invoice hanya bermakna di dalam transaksi.
type paymentTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.PaymentRequestTxRepository = paymentTxRepo{}

func (r paymentTxRepo) LockByID(ctx context.Context, id uuid.UUID) (domain.PaymentRequest, error) {
	row, err := r.q.LockPaymentRequestByID(ctx, id)
	if err != nil {
		return domain.PaymentRequest{}, fmt.Errorf("postgres: lock payment request %s: %w", id, notFound(err))
	}
	return toDomainPaymentRequest(row)
}

func (r paymentTxRepo) UpdateStatus(ctx context.Context, p domain.PaymentRequest) error {
	n, err := r.q.UpdatePaymentRequestStatus(ctx, sqlcgen.UpdatePaymentRequestStatusParams{
		ID: p.ID, Status: string(p.Status), PaidByUserID: p.PaidByUserID, PaidAt: p.PaidAt, UpdatedAt: p.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("postgres: update payment request status: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: update payment request %s: %w", p.ID, domain.ErrNotFound)
	}
	return nil
}

func (r PaymentRequestRepository) ListForMerchant(ctx context.Context, merchantID uuid.UUID, f domain.MerchantPaymentFilter) ([]domain.MerchantPayment, error) {
	if f.Limit <= 0 || f.Limit > math.MaxInt32 {
		return nil, fmt.Errorf("postgres: list payment requests: limit %d tidak valid", f.Limit)
	}
	p := sqlcgen.ListMerchantPaymentRequestsParams{MerchantID: merchantID, RowLimit: int32(f.Limit)}
	if f.After != nil {
		p.CursorAt, p.CursorID = &f.After.CreatedAt, f.After.ID
	}
	rows, err := r.q.ListMerchantPaymentRequests(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("postgres: list payment requests: %w", err)
	}
	out := make([]domain.MerchantPayment, len(rows))
	for i, row := range rows {
		pr, err := toDomainPaymentRequest(row.PaymentRequest)
		if err != nil {
			return nil, err
		}
		out[i] = domain.MerchantPayment{PaymentRequest: pr}
		if row.WebhookEvent != "" {
			out[i].LastWebhook = &domain.WebhookSummary{
				EventType: domain.WebhookEventType(row.WebhookEvent), Status: domain.WebhookStatus(row.WebhookStatus),
				AttemptCount: int(row.WebhookAttempts),
			}
		}
	}
	return out, nil
}
