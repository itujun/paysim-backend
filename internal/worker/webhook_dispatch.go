package worker

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// Signal: sinyal "ada pekerjaan baru" yang tidak pernah memblok pengirim (buffer 1 — sinyal yang
// datang saat putaran berjalan digabung menjadi satu putaran berikutnya). Kehilangan sinyal aman:
// polling Interval tetap menemukan pekerjaannya.
type Signal struct{ ch chan struct{} }

func NewSignal() *Signal { return &Signal{ch: make(chan struct{}, 1)} }

// Notify: dipanggil usecase setelah COMMIT (mis. checkout menulis outbox).
func (s *Signal) Notify() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *Signal) C() <-chan struct{} { return s.ch }

// WebhookDeliverer: usecase pengiriman webhook (webhook.Deliverer).
type WebhookDeliverer interface {
	DeliverDue(ctx context.Context, limit, concurrency int) (int, error)
}

type WebhookDispatchConfig struct {
	Interval time.Duration // polling retry & pengaman bila sinyal hilang
	Workers  int           // pengiriman serentak per putaran
	Timeout  time.Duration // batas satu putaran (> timeout kirim)
}

// WebhookDispatch: satu job untuk pengiriman pertama DAN retry — ClaimDue mengambil event
// pending maupun retrying yang jatuh tempo. Dibangunkan Signal agar webhook baru langsung dikirim.
// Satu putaran mengklaim paling banyak Workers×2 event; sisanya putaran berikutnya (batch tidak
// penuh → menunggu Interval/sinyal; penuh → langsung lanjut via sinyal internal).
func WebhookDispatch(svc WebhookDeliverer, log *zap.Logger, sig *Signal, cfg WebhookDispatchConfig) Job {
	limit := cfg.Workers * 2
	return Job{
		Name:     "webhook_dispatch",
		Interval: cfg.Interval,
		Timeout:  cfg.Timeout,
		Wake:     sig.C(),
		Run: func(ctx context.Context) error {
			n, err := svc.DeliverDue(ctx, limit, cfg.Workers)
			if n > 0 {
				log.Info("webhook diproses", zap.String("job", "webhook_dispatch"), zap.Int("count", n))
			}
			if n == limit { // mungkin masih ada antrean: putaran berikutnya segera
				sig.Notify()
			}
			return err
		},
	}
}
