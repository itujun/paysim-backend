//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/itujun/paysim-backend/internal/config"
	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/observability"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

// tracedPool: pool kedua ke container yang sama, dengan tracer metrik terpasang (wiring main).
func tracedPool(t *testing.T, maxConns int32) (*observability.Metrics, postgres.WalletReader, domain.TxManager, func() int32) {
	t.Helper()
	m := observability.New()
	p, err := postgres.NewPool(context.Background(),
		config.PostgresConfig{URL: pool.Config().ConnString(), MaxConns: maxConns},
		postgres.WithTracer(m.PGTracer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	m.RegisterPGPool(p.Stat)
	return m, postgres.NewWalletReader(p), postgres.NewTxManager(p), func() int32 { return p.Stat().AcquiredConns() }
}

// histogram: count & sum seri histogram bernama name (label opsional key=value).
func histogram(t *testing.T, m *observability.Metrics, name string, label ...string) (count uint64, sum float64) {
	t.Helper()
	for _, mf := range gather(t, m) {
		if mf.GetName() != name {
			continue
		}
		for _, x := range mf.GetMetric() {
			if len(label) == 2 && !hasLabel(x, label[0], label[1]) {
				continue
			}
			count += x.GetHistogram().GetSampleCount()
			sum += x.GetHistogram().GetSampleSum()
		}
	}
	return count, sum
}

func value(t *testing.T, m *observability.Metrics, name string, label ...string) float64 {
	t.Helper()
	for _, mf := range gather(t, m) {
		if mf.GetName() != name {
			continue
		}
		for _, x := range mf.GetMetric() {
			if len(label) == 2 && !hasLabel(x, label[0], label[1]) {
				continue
			}
			if x.GetCounter() != nil {
				return x.GetCounter().GetValue()
			}
			return x.GetGauge().GetValue()
		}
	}
	t.Fatalf("metrik %s %v tidak ada", name, label)
	return 0
}

func gather(t *testing.T, m *observability.Metrics) []*dto.MetricFamily {
	t.Helper()
	mfs, err := m.Gatherer().Gather()
	if err != nil {
		t.Fatal(err)
	}
	return mfs
}

func hasLabel(x *dto.Metric, k, v string) bool {
	for _, l := range x.GetLabel() {
		if l.GetName() == k && l.GetValue() == v {
			return true
		}
	}
	return false
}

// Inti T4.4: "kadang lambat" karena ANTRE ROW LOCK vs ANTRE KONEKSI POOL harus terbedakan dari
// metrik saja. Lock: durasi query LockWalletsByIDs naik, acquire pool tetap cepat. Pool: acquire
// naik, query tetap cepat.
func TestMetrics_LockWaitVsPoolWait_Postgres(t *testing.T) {
	const hold = 300 * time.Millisecond // = jendela RequireBlocks: tx kedua tertahan minimal selama ini
	ctx := context.Background()
	w := pgFixture(t).SeedWallet(t, 100)

	t.Run("antre row lock", func(t *testing.T) {
		m, _, tx, _ := tracedPool(t, 4)
		repotest.RequireBlocks(t, tx, func(ctx context.Context, r domain.Repos) error {
			_, err := r.Wallets.LockByIDs(ctx, w.ID)
			return err
		}, func(ctx context.Context, r domain.Repos) error {
			_, err := r.Wallets.LockByIDs(ctx, w.ID)
			return err
		})

		n, sum := histogram(t, m, "paysim_db_query_duration_seconds", "query", "LockWalletsByIDs")
		// Tx kedua mulai antre sesaat setelah jendela dihitung → toleransi 20%.
		if n != 2 || sum < hold.Seconds()*0.8 {
			t.Errorf("LockWalletsByIDs: %d query, total %.3f dtk; want 2 query, ≥ %.1f dtk (tx kedua menunggu lock)", n, sum, hold.Seconds())
		}
		if n, sum := histogram(t, m, "paysim_db_pool_acquire_duration_seconds"); n == 0 || sum >= hold.Seconds()/2 {
			t.Errorf("acquire pool: %d kali, total %.3f dtk; want cepat (pool tidak penuh)", n, sum)
		}
	})

	t.Run("antre koneksi pool", func(t *testing.T) {
		m, wallets, tx, acquired := tracedPool(t, 1)
		held := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- tx.WithinTx(ctx, func(context.Context, domain.Repos) error {
				close(held)
				<-release // koneksi satu-satunya dipegang, tanpa lock baris
				return nil
			})
		}()
		<-held
		if got := value(t, m, "paysim_db_pool_connections", "state", "acquired"); got != 1 || acquired() != 1 {
			t.Fatalf("koneksi terpakai = %v", got)
		}
		if got := value(t, m, "paysim_db_pool_max_connections"); got != 1 {
			t.Fatalf("max koneksi = %v", got)
		}
		time.AfterFunc(hold, func() { close(release) })
		if _, err := wallets.GetByUserID(ctx, w.UserID); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		if _, sum := histogram(t, m, "paysim_db_pool_acquire_duration_seconds"); sum < hold.Seconds()*0.9 {
			t.Errorf("acquire pool total %.3f dtk; want ≥ %.1f (menunggu koneksi)", sum, hold.Seconds())
		}
		if n, sum := histogram(t, m, "paysim_db_query_duration_seconds", "query", "GetWalletByUserID"); n != 1 || sum >= hold.Seconds()/2 {
			t.Errorf("query: %d kali, %.3f dtk; want 1 query cepat (antre di pool, bukan di DB)", n, sum)
		}
		if got := value(t, m, "paysim_db_pool_empty_acquires_total"); got < 1 {
			t.Errorf("empty acquire = %v; want ≥ 1", got)
		}
		if got := value(t, m, "paysim_db_pool_empty_acquire_wait_seconds_total"); got < hold.Seconds()*0.9 {
			t.Errorf("empty acquire wait = %.3f; want ≥ %.1f", got, hold.Seconds())
		}
		// begin/commit tercatat sebagai label statement transaksi, bukan "other".
		if n, _ := histogram(t, m, "paysim_db_query_duration_seconds", "query", "begin"); n != 1 {
			t.Errorf("begin = %d; want 1", n)
		}
	})
}

// Backlog outbox: due (jatuh tempo, belum diklaim), scheduled (menunggu), umur due tertua.
// Epoch 1900: semua event sisa test lain (≥ 1990) terhitung scheduled, jadi due = milik test ini.
func TestWebhookBacklog_Postgres(t *testing.T) {
	ctx := context.Background()
	f := repotest.WebhookFixture{
		Tx: postgres.NewTxManager(pool), Delivery: postgres.NewWebhookDeliveryRepository(pool),
		Payment: repotest.PaymentFixture{Users: postgres.NewUserRepository(pool), Merchants: postgres.NewMerchantRepository(pool)},
	}
	repo := postgres.NewWebhookDeliveryRepository(pool)
	now := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	before, err := repo.Backlog(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if before.Due != 0 || before.OldestDueAge != 0 {
		t.Fatalf("awal: %+v; want tanpa event jatuh tempo", before)
	}
	m, _ := f.Payment.SeedMerchant(t)
	// Kuras semua event test ini (termasuk yang terjadwal) agar tidak diklaim contract lain yang
	// memakai epoch lebih baru.
	drain := func(at time.Time) {
		claimed, err := f.Delivery.ClaimDue(ctx, at, time.Minute, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range claimed {
			x := c.Log
			x.Record(domain.WebhookAttempt{Permanent: true, Err: "drain"}, domain.RetryPolicy{MaxAttempts: 1}, at, nil)
			if err := f.Delivery.SaveResult(ctx, x); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { drain(now.Add(2 * time.Hour)) })
	f.Enqueue(t, m, now.Add(-90*time.Second))
	f.Enqueue(t, m, now.Add(-30*time.Second))
	f.Enqueue(t, m, now.Add(time.Hour))

	got, err := repo.Backlog(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Due != 2 || got.Scheduled != before.Scheduled+1 || got.OldestDueAge != 90*time.Second {
		t.Errorf("backlog = %+v (sebelum %+v); want due 2, scheduled +1, umur tertua 90s", got, before)
	}
	// Event yang diklaim (lease) keluar dari due; yang final keluar dari backlog.
	claimed, err := f.Delivery.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("klaim: %d %v", len(claimed), err)
	}
	if got, _ := repo.Backlog(ctx, now); got.Due != 0 || got.Scheduled != before.Scheduled+3 {
		t.Errorf("setelah klaim: %+v; want due 0, scheduled +3", got)
	}
	// Lease 1 menit habis → kedua event kembali jatuh tempo, lalu dibuat final.
	drain(now.Add(time.Minute))
	if got, _ := repo.Backlog(ctx, now); got.Scheduled != before.Scheduled+1 {
		t.Errorf("setelah final: %+v; want scheduled +1 (failed keluar dari backlog)", got)
	}
}
