package worker

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// PaymentExpirer: usecase yang dibutuhkan scanner auto-expire (payment.Service).
type PaymentExpirer interface {
	ExpireDue(ctx context.Context, batch int) (int, error)
}

// PaymentExpiry: scanner auto-expire invoice pending yang lewat expires_at (T2.3). Checkout tidak
// bergantung padanya (PaymentRequest.IsExpired) — scanner merapikan status untuk daftar invoice
// merchant & admin, jadi interval longgar (default 1 menit) sudah cukup.
func PaymentExpiry(svc PaymentExpirer, log *zap.Logger, interval time.Duration, batch int) Job {
	return Job{
		Name:     "payment_expiry",
		Interval: interval,
		Timeout:  min(interval, 30*time.Second),
		Run: func(ctx context.Context) error {
			n, err := svc.ExpireDue(ctx, batch)
			if n > 0 {
				log.Info("invoice kedaluwarsa ditandai expired", zap.String("job", "payment_expiry"), zap.Int("count", n))
			}
			return err
		},
	}
}
