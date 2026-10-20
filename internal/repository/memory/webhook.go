package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	errWebhookCheck  = errors.New("memory: melanggar CHECK webhook_logs")
	errWebhookFK     = errors.New("memory: melanggar FK webhook_logs")
	errWebhookUnique = errors.New("memory: melanggar UNIQUE uq_webhook_logs_payment_event")
)

// webhookScope: outbox milik satu WithinTx (rollback membuang event lewat snapshot).
type webhookScope struct{ s *txScope }

var _ domain.WebhookTxRepository = webhookScope{}

// Enqueue meniru constraint 000011 + guard "merchant dikunci tx ini" (kunci induk dulu).
func (w webhookScope) Enqueue(_ context.Context, log domain.WebhookLog) error {
	s := w.s
	if err := s.enter(); err != nil {
		return err
	}
	if err := checkWebhook(log); err != nil {
		return err
	}
	if _, ok := s.l.merchants[log.MerchantID]; !ok {
		return errWebhookFK
	}
	if !s.lockedMerchants[log.MerchantID] {
		return fmt.Errorf("%w: merchant %s", errParentNotLocked, log.MerchantID)
	}
	if log.PaymentRequestID != nil {
		if _, ok := s.l.payments[*log.PaymentRequestID]; !ok {
			return errWebhookFK
		}
		// uq_webhook_logs_payment_event (000012): unik hanya untuk payment.succeeded.
		for _, x := range s.l.webhooks {
			if log.EventType == domain.WebhookPaymentSucceeded && x.PaymentRequestID != nil &&
				*x.PaymentRequestID == *log.PaymentRequestID && x.EventType == log.EventType {
				return errWebhookUnique
			}
		}
	}
	if _, ok := s.l.webhooks[log.ID]; ok {
		return errWebhookUnique
	}
	log.Payload = bytes.Clone(log.Payload)
	s.l.webhooks[log.ID] = log
	return nil
}

func checkWebhook(w domain.WebhookLog) error {
	open := w.Status == domain.WebhookPending || w.Status == domain.WebhookRetrying
	switch {
	case !slices.Contains(domain.WebhookEventTypes(), w.EventType), !slices.Contains(domain.WebhookStatuses(), w.Status),
		w.TargetURL == "", w.AttemptCount < 0, len(w.Payload) == 0,
		open != (w.NextRetryAt != nil), (w.Status == domain.WebhookDelivered) != (w.DeliveredAt != nil):
		return fmt.Errorf("%w: %+v", errWebhookCheck, w)
	}
	return nil
}

// WebhookDeliveryRepository: klaim & hasil pengiriman. Mutex Ledger setara row lock; SKIP LOCKED
// tidak relevan (tx lain memegang seluruh Ledger, klaim menunggunya).
type WebhookDeliveryRepository struct {
	l *Ledger
}

var _ domain.WebhookDeliveryRepository = WebhookDeliveryRepository{}

func (l *Ledger) Webhooks() WebhookDeliveryRepository { return WebhookDeliveryRepository{l: l} }

func (r WebhookDeliveryRepository) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]domain.ClaimedWebhook, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 || lease <= 0 {
		return nil, fmt.Errorf("memory: claim webhooks: limit %d / lease %v tidak valid", limit, lease)
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	due := slices.DeleteFunc(slices.Collect(maps.Values(r.l.webhooks)), func(w domain.WebhookLog) bool {
		open := w.Status == domain.WebhookPending || w.Status == domain.WebhookRetrying
		return !open || w.NextRetryAt.After(now)
	})
	slices.SortFunc(due, func(a, b domain.WebhookLog) int { return a.NextRetryAt.Compare(*b.NextRetryAt) })
	out := make([]domain.ClaimedWebhook, 0, min(limit, len(due)))
	for _, w := range due[:min(limit, len(due))] {
		until := now.Add(lease)
		w.AttemptCount++
		w.LastAttemptedAt, w.NextRetryAt = new(now), &until
		r.l.webhooks[w.ID] = w
		out = append(out, domain.ClaimedWebhook{Log: w, SecretEnc: bytes.Clone(r.l.merchants[w.MerchantID].WebhookSecretEnc)})
	}
	return out, nil
}

func (r WebhookDeliveryRepository) SaveResult(ctx context.Context, w domain.WebhookLog) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	cur, ok := r.l.webhooks[w.ID]
	if !ok || cur.AttemptCount != w.AttemptCount {
		return fmt.Errorf("memory: webhook %s percobaan %d: %w", w.ID, w.AttemptCount, domain.ErrWebhookLeaseLost)
	}
	cur.Status, cur.NextRetryAt, cur.LastAttemptedAt = w.Status, w.NextRetryAt, w.LastAttemptedAt
	cur.ResponseStatusCode, cur.LastError, cur.DeliveredAt = w.ResponseStatusCode, w.LastError, w.DeliveredAt
	if err := checkWebhook(cur); err != nil {
		return err
	}
	r.l.webhooks[w.ID] = cur
	return nil
}

// ---- Helper khusus test ----

// Get: event tersimpan (setara SELECT manual).
func (r WebhookDeliveryRepository) Get(id uuid.UUID) (domain.WebhookLog, bool) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	w, ok := r.l.webhooks[id]
	return w, ok
}

// All: semua event, urut created_at lalu id.
func (r WebhookDeliveryRepository) All() []domain.WebhookLog {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	out := slices.Collect(maps.Values(r.l.webhooks))
	slices.SortFunc(out, func(a, b domain.WebhookLog) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return bytes.Compare(a.ID[:], b.ID[:])
	})
	return out
}

// SetNextRetryAt: memajukan jadwal (setara UPDATE manual) — test retry tanpa menunggu backoff.
func (r WebhookDeliveryRepository) SetNextRetryAt(id uuid.UUID, at time.Time) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	w := r.l.webhooks[id]
	w.NextRetryAt = &at
	r.l.webhooks[id] = w
}
