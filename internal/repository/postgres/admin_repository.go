package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// AdminRepository: baca lintas pengguna untuk panel admin + retry manual webhook.
type AdminRepository struct {
	q *sqlcgen.Queries
}

var _ domain.AdminReader = AdminRepository{}

func NewAdminRepository(pool *pgxpool.Pool) AdminRepository {
	return AdminRepository{q: sqlcgen.New(pool)}
}

func rowLimit(n int) (int32, error) {
	if n <= 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("limit %d tidak valid", n)
	}
	return int32(n), nil
}

func (r AdminRepository) ListTransactions(ctx context.Context, f domain.AdminTransactionFilter) ([]domain.AdminTransaction, error) {
	limit, err := rowLimit(f.Limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: admin transactions: %w", err)
	}
	p := sqlcgen.AdminListTransactionsParams{
		Types: make([]string, len(f.Types)), WalletID: f.WalletID, MerchantID: f.MerchantID,
		FromTime: f.From, ToTime: f.To, RowLimit: limit,
	}
	for i, t := range f.Types {
		p.Types[i] = string(t)
	}
	if f.After != nil {
		p.CursorAt, p.CursorID = &f.After.CreatedAt, f.After.ID
	}
	rows, err := r.q.AdminListTransactions(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("postgres: admin transactions: %w", err)
	}
	out := make([]domain.AdminTransaction, len(rows))
	for i, row := range rows {
		t, err := toDomainTransaction(row.Transaction)
		if err != nil {
			return nil, err
		}
		out[i] = domain.AdminTransaction{Transaction: t, OwnerEmail: row.OwnerEmail}
	}
	return out, nil
}

func (r AdminRepository) ListWebhooks(ctx context.Context, f domain.AdminWebhookFilter) ([]domain.AdminWebhook, error) {
	limit, err := rowLimit(f.Limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: admin webhooks: %w", err)
	}
	p := sqlcgen.AdminListWebhooksParams{MerchantID: f.MerchantID, RowLimit: limit}
	if f.Status != nil {
		p.Status = pgtype.Text{String: string(*f.Status), Valid: true}
	}
	if f.After != nil {
		p.CursorAt, p.CursorID = &f.After.CreatedAt, f.After.ID
	}
	rows, err := r.q.AdminListWebhooks(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("postgres: admin webhooks: %w", err)
	}
	out := make([]domain.AdminWebhook, len(rows))
	for i, row := range rows {
		out[i] = domain.AdminWebhook{MerchantName: row.MerchantName, WebhookLog: webhookLogFrom(
			row.ID, row.MerchantID, row.PaymentRequestID, row.EventType, row.TargetUrl, row.Status, row.AttemptCount,
			row.NextRetryAt, row.LastAttemptedAt, row.ResponseStatusCode, row.LastError, row.DeliveredAt, row.CreatedAt)}
	}
	return out, nil
}

func (r AdminRepository) RetryWebhook(ctx context.Context, id uuid.UUID, now time.Time) (domain.WebhookLog, error) {
	row, err := r.q.AdminRetryWebhook(ctx, sqlcgen.AdminRetryWebhookParams{ID: id, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		// Bedakan "tidak ada" dari "bukan failed" (dibaca setelahnya: hanya untuk pesan error).
		if _, err := r.q.AdminWebhookStatus(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return domain.WebhookLog{}, fmt.Errorf("postgres: webhook %s: %w", id, domain.ErrNotFound)
		} else if err != nil {
			return domain.WebhookLog{}, fmt.Errorf("postgres: webhook status: %w", err)
		}
		return domain.WebhookLog{}, fmt.Errorf("postgres: webhook %s: %w", id, domain.ErrWebhookNotRetryable)
	}
	if err != nil {
		return domain.WebhookLog{}, fmt.Errorf("postgres: retry webhook: %w", err)
	}
	return webhookLogFrom(row.ID, row.MerchantID, row.PaymentRequestID, row.EventType, row.TargetUrl, row.Status,
		row.AttemptCount, row.NextRetryAt, row.LastAttemptedAt, row.ResponseStatusCode, row.LastError, row.DeliveredAt, row.CreatedAt), nil
}

// webhookLogFrom: kolom webhook_logs tanpa payload (query admin) → domain.
func webhookLogFrom(id, merchantID uuid.UUID, paymentID *uuid.UUID, event, target, status string, attempts int32,
	nextRetry, lastAttempt *time.Time, code pgtype.Int4, lastErr pgtype.Text, delivered *time.Time, created time.Time,
) domain.WebhookLog {
	w := domain.WebhookLog{
		ID: id, MerchantID: merchantID, PaymentRequestID: paymentID, EventType: domain.WebhookEventType(event),
		TargetURL: target, Status: domain.WebhookStatus(status), AttemptCount: int(attempts), NextRetryAt: nextRetry,
		LastAttemptedAt: lastAttempt, DeliveredAt: delivered, CreatedAt: created,
	}
	if code.Valid {
		w.ResponseStatusCode = new(int(code.Int32))
	}
	if lastErr.Valid {
		w.LastError = &lastErr.String
	}
	return w
}
