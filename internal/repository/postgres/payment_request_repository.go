package postgres

import (
	"context"
	"fmt"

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
