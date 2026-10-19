package repotest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// WebhookFixture: outbox (lewat TxManager) + repository pengiriman dari satu implementasi.
type WebhookFixture struct {
	Tx       domain.TxManager
	Payment  PaymentFixture // seed merchant
	Delivery domain.WebhookDeliveryRepository
	// MaxConcurrency: lihat WalletFixture (0 = tanpa batas).
	MaxConcurrency int
}

// Enqueue menyimpan event lewat jalur asli: tx yang mengunci merchant lalu INSERT outbox.
func (f WebhookFixture) Enqueue(t *testing.T, m domain.Merchant, at time.Time) domain.WebhookLog {
	t.Helper()
	w, err := domain.NewWebhookLog(m.ID, nil, domain.WebhookPaymentSucceeded, m.CallbackURL, map[string]string{"k": "v"}, at)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Tx.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		if _, err := r.Merchants.LockByID(ctx, m.ID); err != nil {
			return err
		}
		return r.Webhooks.Enqueue(ctx, w)
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// EnqueueFor: event untuk invoice p (ringkasan webhook di daftar invoice merchant).
func (f WebhookFixture) EnqueueFor(t *testing.T, m domain.Merchant, p domain.PaymentRequest, typ domain.WebhookEventType, at time.Time) domain.WebhookLog {
	t.Helper()
	w, err := domain.NewWebhookLog(m.ID, new(p.ID), typ, m.CallbackURL, map[string]string{}, at)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Tx.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		if _, err := r.Payments.LockByID(ctx, p.ID); err != nil {
			return err
		}
		if _, err := r.Merchants.LockByID(ctx, m.ID); err != nil {
			return err
		}
		return r.Webhooks.Enqueue(ctx, w)
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// RunWebhookRepoContract. ClaimDue bersifat global (semua merchant) — setiap subtest memakai
// epoch waktu sendiri jauh di masa lalu dan menguras event jatuh temponya sebelum selesai.
func RunWebhookRepoContract(t *testing.T, factory func(t *testing.T) WebhookFixture) {
	ctx := context.Background()
	const lease = time.Minute

	t.Run("klaim: jatuh tempo saja, paling lama dulu, attempt+1, lease menyembunyikan event", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		enc := []byte{1, 2, 3}
		if err := f.Payment.Settings.SetWebhookSecret(ctx, m.ID, enc); err != nil {
			t.Fatal(err)
		}
		epoch := time.Date(2003, 1, 1, 0, 0, 0, 0, time.UTC)
		newer := f.Enqueue(t, m, epoch.Add(-time.Minute))
		older := f.Enqueue(t, m, epoch.Add(-2*time.Minute))
		f.Enqueue(t, m, epoch.Add(2*time.Hour)) // belum jatuh tempo selama subtest ini

		got, err := f.Delivery.ClaimDue(ctx, epoch, lease, 1)
		if err != nil || len(got) != 1 || got[0].Log.ID != older.ID {
			t.Fatalf("klaim pertama = %+v err %v; want event paling lama", got, err)
		}
		c := got[0]
		if c.Log.AttemptCount != 1 || c.Log.LastAttemptedAt == nil || !c.Log.LastAttemptedAt.Equal(epoch) ||
			c.Log.NextRetryAt == nil || !c.Log.NextRetryAt.Equal(epoch.Add(lease)) || string(c.SecretEnc) != string(enc) {
			t.Errorf("event terklaim = %+v secret %v", c.Log, c.SecretEnc)
		}
		if string(c.Log.Payload) == "" || c.Log.TargetURL != m.CallbackURL || c.Log.EventType != domain.WebhookPaymentSucceeded {
			t.Errorf("isi event hilang: %+v", c.Log)
		}
		got, _ = f.Delivery.ClaimDue(ctx, epoch, lease, 10)
		if len(got) != 1 || got[0].Log.ID != newer.ID {
			t.Fatalf("klaim kedua = %d event; want hanya yang lebih baru (yang lama di-lease)", len(got))
		}
		// Lease habis tanpa hasil (worker mati) → diklaim ulang, percobaan ke-2.
		got, _ = f.Delivery.ClaimDue(ctx, epoch.Add(lease), lease, 10)
		// next_retry_at keduanya sama (lease yang sama) → urutan di antara keduanya tidak ditentukan.
		if len(got) != 2 || got[0].Log.AttemptCount != 2 || got[1].Log.AttemptCount != 2 ||
			(got[0].Log.ID != older.ID && got[1].Log.ID != older.ID) {
			t.Fatalf("setelah lease habis: %d event; want keduanya diklaim ulang, attempt 2", len(got))
		}
		drain(t, f, epoch.Add(3*time.Hour)) // termasuk event yang belum jatuh tempo
	})

	t.Run("SaveResult: hanya percobaan yang sama; delivered/failed tidak diklaim lagi", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		epoch := time.Date(2004, 1, 1, 0, 0, 0, 0, time.UTC)
		f.Enqueue(t, m, epoch)
		first, _ := f.Delivery.ClaimDue(ctx, epoch, lease, 10)
		if len(first) != 1 {
			t.Fatalf("%d event", len(first))
		}
		stale := first[0].Log
		again, _ := f.Delivery.ClaimDue(ctx, epoch.Add(lease), lease, 10) // lease habis, attempt 2
		if len(again) != 1 {
			t.Fatalf("%d event", len(again))
		}
		policy := domain.RetryPolicy{MaxAttempts: 5, Base: time.Second}
		stale.Record(domain.WebhookAttempt{StatusCode: 200}, policy, epoch.Add(lease), nil)
		if err := f.Delivery.SaveResult(ctx, stale); !errors.Is(err, domain.ErrWebhookLeaseLost) {
			t.Fatalf("hasil percobaan basi disimpan: %v", err)
		}
		cur := again[0].Log
		cur.Record(domain.WebhookAttempt{StatusCode: 200}, policy, epoch.Add(lease), nil)
		if err := f.Delivery.SaveResult(ctx, cur); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.Delivery.ClaimDue(ctx, epoch.Add(24*time.Hour), lease, 10); len(got) != 0 {
			t.Fatalf("event delivered diklaim lagi: %+v", got)
		}

		f.Enqueue(t, m, epoch)
		c, _ := f.Delivery.ClaimDue(ctx, epoch.Add(25*time.Hour), lease, 10)
		if len(c) != 1 {
			t.Fatalf("%d event", len(c))
		}
		w := c[0].Log
		w.Record(domain.WebhookAttempt{StatusCode: 500}, policy, epoch.Add(25*time.Hour), nil) // retrying +1 dtk
		if err := f.Delivery.SaveResult(ctx, w); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.Delivery.ClaimDue(ctx, epoch.Add(25*time.Hour), lease, 10); len(got) != 0 {
			t.Fatal("retrying diklaim sebelum next_retry_at")
		}
		got, _ := f.Delivery.ClaimDue(ctx, epoch.Add(25*time.Hour+time.Second), lease, 10)
		if len(got) != 1 || got[0].Log.Status != domain.WebhookRetrying || got[0].Log.AttemptCount != 2 ||
			got[0].Log.ResponseStatusCode == nil || *got[0].Log.ResponseStatusCode != 500 {
			t.Fatalf("retry = %+v", got)
		}
		drain(t, f, epoch.Add(48*time.Hour))
	})

	t.Run("daftar invoice merchant membawa event terakhir & status kirimnya", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		epoch := time.Date(2006, 1, 1, 0, 0, 0, 0, time.UTC)
		p := f.Payment.SeedPayment(t, m, epoch, time.Hour)
		f.EnqueueFor(t, m, p, domain.WebhookPaymentSucceeded, epoch)
		f.EnqueueFor(t, m, p, domain.WebhookRefundFailed, epoch.Add(time.Minute)) // terbaru
		claimed, _ := f.Delivery.ClaimDue(ctx, epoch.Add(2*time.Minute), lease, 10)
		for _, c := range claimed {
			if c.Log.EventType != domain.WebhookRefundFailed {
				continue
			}
			w := c.Log
			w.Record(domain.WebhookAttempt{StatusCode: 500}, domain.RetryPolicy{MaxAttempts: 5, Base: time.Hour}, epoch.Add(2*time.Minute), nil)
			if err := f.Delivery.SaveResult(ctx, w); err != nil {
				t.Fatal(err)
			}
		}
		list, err := f.Payment.Payments.ListForMerchant(ctx, m.ID, domain.MerchantPaymentFilter{Limit: 10})
		if err != nil || len(list) != 1 || list[0].LastWebhook == nil {
			t.Fatalf("list = %+v err %v", list, err)
		}
		if s := *list[0].LastWebhook; s.EventType != domain.WebhookRefundFailed || s.Status != domain.WebhookRetrying || s.AttemptCount != 1 {
			t.Errorf("ringkasan = %+v; want refund.failed retrying 1 percobaan", s)
		}
		drain(t, f, epoch.Add(48*time.Hour))
	})

	t.Run("klaim serentak: setiap event diklaim tepat sekali", func(t *testing.T) {
		f := factory(t)
		m, _ := f.Payment.SeedMerchant(t)
		epoch := time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)
		const events, workers = 30, 6
		if f.MaxConcurrency > 0 && f.MaxConcurrency < workers {
			t.Fatalf("MaxConcurrency=%d < %d", f.MaxConcurrency, workers)
		}
		for i := range events {
			f.Enqueue(t, m, epoch.Add(time.Duration(i)*time.Millisecond))
		}
		var (
			mu   sync.Mutex
			seen = map[uuid.UUID]int{}
			wg   sync.WaitGroup
		)
		start := make(chan struct{})
		for range workers {
			wg.Go(func() {
				<-start
				// Batas iterasi: tanpa lease event selalu bisa diklaim lagi → gagal jelas, bukan menggantung.
				for range events {
					got, err := f.Delivery.ClaimDue(ctx, epoch.Add(time.Second), lease, 4)
					if err != nil {
						t.Error(err)
						return
					}
					if len(got) == 0 {
						return
					}
					mu.Lock()
					for _, c := range got {
						seen[c.Log.ID]++
					}
					mu.Unlock()
				}
			})
		}
		close(start)
		wg.Wait()
		if len(seen) != events {
			t.Fatalf("%d event terklaim; want %d", len(seen), events)
		}
		for id, n := range seen {
			if n != 1 {
				t.Errorf("event %s diklaim %d kali dalam satu lease", id, n)
			}
		}
		drain(t, f, epoch.Add(time.Hour))
	})
}

// drain: tandai semua event yang jatuh tempo pada `at` sebagai failed (sisa subtest tidak bocor
// ke subtest lain yang memakai epoch lebih baru).
func drain(t *testing.T, f WebhookFixture, at time.Time) {
	t.Helper()
	for {
		got, err := f.Delivery.ClaimDue(context.Background(), at, time.Minute, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			return
		}
		for _, c := range got {
			w := c.Log
			w.Record(domain.WebhookAttempt{Permanent: true, Err: "drain"}, domain.RetryPolicy{MaxAttempts: 1}, at, nil)
			if err := f.Delivery.SaveResult(context.Background(), w); err != nil {
				t.Fatal(err)
			}
		}
	}
}
