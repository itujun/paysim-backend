package postgres

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

// webhookTxRepo sengaja tidak diekspor: event outbox hanya boleh di-INSERT di dalam tx pemicunya.
type webhookTxRepo struct {
	q *sqlcgen.Queries
}

var _ domain.WebhookTxRepository = webhookTxRepo{}

func (r webhookTxRepo) Enqueue(ctx context.Context, w domain.WebhookLog) error {
	err := r.q.InsertWebhookLog(ctx, sqlcgen.InsertWebhookLogParams{
		ID: w.ID, MerchantID: w.MerchantID, PaymentRequestID: w.PaymentRequestID, EventType: string(w.EventType),
		Payload: w.Payload, TargetUrl: w.TargetURL, Status: string(w.Status), NextRetryAt: w.NextRetryAt, CreatedAt: w.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("postgres: enqueue webhook: %w", err)
	}
	return nil
}

// WebhookDeliveryRepository: klaim & hasil pengiriman (worker, di luar tx saldo).
type WebhookDeliveryRepository struct {
	q *sqlcgen.Queries
}

var _ domain.WebhookDeliveryRepository = WebhookDeliveryRepository{}

func NewWebhookDeliveryRepository(pool *pgxpool.Pool) WebhookDeliveryRepository {
	return WebhookDeliveryRepository{q: sqlcgen.New(pool)}
}

func (r WebhookDeliveryRepository) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]domain.ClaimedWebhook, error) {
	if limit <= 0 || limit > math.MaxInt32 || lease <= 0 {
		return nil, fmt.Errorf("postgres: claim webhooks: limit %d / lease %v tidak valid", limit, lease)
	}
	rows, err := r.q.ClaimDueWebhooks(ctx, sqlcgen.ClaimDueWebhooksParams{Now: now, LeaseUntil: now.Add(lease), Batch: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("postgres: claim webhooks: %w", err)
	}
	out := make([]domain.ClaimedWebhook, len(rows))
	for i, row := range rows {
		w := domain.WebhookLog{
			ID: row.ID, MerchantID: row.MerchantID, PaymentRequestID: row.PaymentRequestID,
			EventType: domain.WebhookEventType(row.EventType), Payload: []byte(row.Payload), TargetURL: row.TargetUrl,
			Status: domain.WebhookStatus(row.Status), AttemptCount: int(row.AttemptCount), NextRetryAt: row.NextRetryAt,
			LastAttemptedAt: row.LastAttemptedAt, DeliveredAt: row.DeliveredAt, CreatedAt: row.CreatedAt,
		}
		if row.ResponseStatusCode.Valid {
			w.ResponseStatusCode = new(int(row.ResponseStatusCode.Int32))
		}
		if row.LastError.Valid {
			w.LastError = &row.LastError.String
		}
		out[i] = domain.ClaimedWebhook{Log: w, SecretEnc: row.WebhookSecretEnc}
	}
	return out, nil
}

func (r WebhookDeliveryRepository) SaveResult(ctx context.Context, w domain.WebhookLog) error {
	p := sqlcgen.SaveWebhookResultParams{
		ID: w.ID, AttemptCount: int32(w.AttemptCount), Status: string(w.Status), NextRetryAt: w.NextRetryAt, //nolint:gosec // attempt_count kecil (≤ MaxAttempts)
		LastAttemptedAt: w.LastAttemptedAt, DeliveredAt: w.DeliveredAt,
	}
	if w.ResponseStatusCode != nil {
		p.ResponseStatusCode = pgtype.Int4{Int32: int32(*w.ResponseStatusCode), Valid: true} //nolint:gosec // kode status HTTP
	}
	if w.LastError != nil {
		p.LastError = pgtype.Text{String: *w.LastError, Valid: true}
	}
	n, err := r.q.SaveWebhookResult(ctx, p)
	if err != nil {
		return fmt.Errorf("postgres: save webhook result: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("postgres: webhook %s percobaan %d: %w", w.ID, w.AttemptCount, domain.ErrWebhookLeaseLost)
	}
	return nil
}

// WebhookBacklog: ukuran antrean outbox saat ini (metrik T4.4, dibaca tiap scrape).
type WebhookBacklog struct {
	Due          int64         // jatuh tempo, belum diklaim dispatcher
	Scheduled    int64         // menunggu jadwal retry atau sedang dikirim (lease)
	OldestDueAge time.Duration // umur event jatuh tempo tertua; 0 bila tidak ada
}

func (r WebhookDeliveryRepository) Backlog(ctx context.Context, now time.Time) (WebhookBacklog, error) {
	row, err := r.q.WebhookBacklog(ctx, now)
	if err != nil {
		return WebhookBacklog{}, fmt.Errorf("postgres: webhook backlog: %w", err)
	}
	return WebhookBacklog{
		Due: row.Due, Scheduled: row.Scheduled,
		OldestDueAge: time.Duration(row.OldestDueAgeSeconds * float64(time.Second)),
	}, nil
}
