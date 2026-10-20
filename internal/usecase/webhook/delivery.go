// Package webhook berisi pengiriman webhook keluar PaySim → merchant (T2.7–T2.8): outbox,
// tanda tangan, retry. Secret per merchant dikelola usecase merchant.
package webhook

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/webhooksig"
)

// Header yang dikirim bersama setiap webhook (selain webhooksig.Header).
const (
	HeaderEventID   = "PaySim-Event-Id"   // = webhook_logs.id; merchant men-dedupe (at-least-once)
	HeaderEventType = "PaySim-Event-Type" // mis. payment.succeeded
)

// DeliveryDeps: pengiriman webhook (worker). Terpisah dari Deps rotasi secret.
type DeliveryDeps struct {
	Repo    domain.WebhookDeliveryRepository
	Sender  domain.WebhookSender
	Secrets domain.SecretCipher
	Policy  domain.RetryPolicy
	// Lease: berapa lama event yang diklaim tidak terlihat worker lain. Wajib > timeout kirim,
	// agar event tidak diklaim ulang saat percobaan pertama masih berjalan.
	Lease time.Duration
	Now   func() time.Time // nil = time.Now
	Rand  func() float64   // jitter backoff; nil = domain.DefaultRetryRand
}

type Deliverer struct {
	d DeliveryDeps
}

func NewDeliverer(d DeliveryDeps) *Deliverer {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = domain.DefaultRetryRand
	}
	return &Deliverer{d: d}
}

// DeliverDue: satu putaran — klaim paling banyak limit event jatuh tempo (pending & retrying =
// pengiriman pertama dan retry lewat jalur yang sama), kirim dengan paling banyak concurrency
// percobaan serentak, simpan hasilnya. Mengembalikan jumlah event yang diklaim. Kembali setelah
// semua percobaan selesai (shutdown menunggu putaran ini).
func (s *Deliverer) DeliverDue(ctx context.Context, limit, concurrency int) (int, error) {
	if limit <= 0 || concurrency <= 0 {
		return 0, fmt.Errorf("webhook: limit %d / concurrency %d harus > 0", limit, concurrency)
	}
	claimed, err := s.d.Repo.ClaimDue(ctx, s.d.Now(), s.d.Lease, limit)
	if err != nil {
		return 0, err
	}
	sem := make(chan struct{}, concurrency)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, c := range claimed {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := s.deliver(ctx, c); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return len(claimed), errors.Join(errs...)
}

// deliver: satu percobaan untuk satu event yang sudah diklaim.
func (s *Deliverer) deliver(ctx context.Context, c domain.ClaimedWebhook) error {
	w := c.Log
	attempt := s.attempt(ctx, c)
	// Disimpan dengan ctx tanpa pembatalan: hasil percobaan yang sudah terjadi jangan hilang hanya
	// karena shutdown tepat saat itu (bila tetap gagal, lease habis → dikirim ulang, at-least-once).
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	w.Record(attempt, s.d.Policy, s.d.Now(), s.d.Rand)
	if err := s.d.Repo.SaveResult(saveCtx, w); err != nil {
		if errors.Is(err, domain.ErrWebhookLeaseLost) {
			return nil // percobaan lain sudah memegang event ini; hasilnya yang berlaku
		}
		return fmt.Errorf("webhook %s: simpan hasil: %w", w.ID, err)
	}
	return nil
}

func (s *Deliverer) attempt(ctx context.Context, c domain.ClaimedWebhook) domain.WebhookAttempt {
	if c.SecretEnc == nil { // merchant lama (sebelum T2.6): jangan kirim tanpa tanda tangan
		return domain.WebhookAttempt{Permanent: true, Err: "merchant belum punya webhook secret — rotate secret di dashboard"}
	}
	secret, err := s.d.Secrets.Open(c.SecretEnc)
	if err != nil {
		return domain.WebhookAttempt{Permanent: true, Err: "webhook secret tidak bisa dibuka (WEBHOOK_SECRET_KEY berubah?) — rotate secret"}
	}
	headers := map[string]string{
		webhooksig.Header: webhooksig.Sign(secret, s.d.Now(), c.Log.Payload),
		HeaderEventID:     c.Log.ID.String(),
		HeaderEventType:   string(c.Log.EventType),
	}
	status, err := s.d.Sender.Send(ctx, c.Log.TargetURL, headers, c.Log.Payload)
	a := domain.WebhookAttempt{StatusCode: status}
	if err != nil {
		a.Err = err.Error()
		a.Permanent = errors.Is(err, domain.ErrWebhookTargetInvalid)
	}
	return a
}
