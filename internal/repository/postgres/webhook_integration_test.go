//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestWebhookRepoContract_Postgres(t *testing.T) {
	repotest.RunWebhookRepoContract(t, func(*testing.T) repotest.WebhookFixture {
		return repotest.WebhookFixture{
			Tx:             postgres.NewTxManager(pool),
			Delivery:       postgres.NewWebhookDeliveryRepository(pool),
			MaxConcurrency: int(pool.Config().MaxConns),
			Payment: repotest.PaymentFixture{
				Users: postgres.NewUserRepository(pool), Merchants: postgres.NewMerchantRepository(pool),
				Payments: postgres.NewPaymentRequestRepository(pool), Settings: postgres.NewMerchantRepository(pool),
			},
		}
	})
}

// Dispatcher tidak boleh tertahan oleh baris yang sedang dikunci tx lain (mis. admin retry,
// atau klaim worker lain yang belum COMMIT): dilewati, bukan ditunggu.
func TestClaimDue_SkipsLockedRows_Postgres(t *testing.T) {
	ctx := context.Background()
	f := repotest.WebhookFixture{
		Tx: postgres.NewTxManager(pool), Delivery: postgres.NewWebhookDeliveryRepository(pool),
		Payment: repotest.PaymentFixture{Users: postgres.NewUserRepository(pool), Merchants: postgres.NewMerchantRepository(pool)},
	}
	m, _ := f.Payment.SeedMerchant(t)
	epoch := time.Date(1997, 1, 1, 0, 0, 0, 0, time.UTC) // epoch tersendiri (lihat contract)
	locked := f.Enqueue(t, m, epoch.Add(-2*time.Minute))
	free := f.Enqueue(t, m, epoch.Add(-time.Minute))

	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT 1 FROM webhook_logs WHERE id = $1 FOR NO KEY UPDATE`, locked.ID); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	got, err := f.Delivery.ClaimDue(runCtx, epoch, time.Minute, 10)
	if err != nil || len(got) != 1 || got[0].Log.ID != free.ID {
		t.Fatalf("klaim saat satu baris terkunci: %d event err %v; want hanya yang bebas, tanpa menunggu", len(got), err)
	}
	_ = holder.Rollback(ctx)
	got, err = f.Delivery.ClaimDue(ctx, epoch, time.Minute, 10)
	if err != nil || len(got) != 1 || got[0].Log.ID != locked.ID {
		t.Fatalf("setelah lock lepas: %d event err %v", len(got), err)
	}
	// Kuras: tandai failed agar tidak bocor ke test lain.
	w := got[0].Log
	w.Record(domain.WebhookAttempt{Permanent: true, Err: "drain"}, domain.RetryPolicy{MaxAttempts: 1}, epoch, nil)
	if err := f.Delivery.SaveResult(ctx, w); err != nil {
		t.Fatal(err)
	}
	// Event "free" sudah diklaim pertama (lease 1 menit sejak epoch) — tandai failed juga.
	again, _ := f.Delivery.ClaimDue(ctx, epoch.Add(time.Hour), time.Minute, 10)
	for _, c := range again {
		x := c.Log
		x.Record(domain.WebhookAttempt{Permanent: true, Err: "drain"}, domain.RetryPolicy{MaxAttempts: 1}, epoch, nil)
		if err := f.Delivery.SaveResult(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
}
