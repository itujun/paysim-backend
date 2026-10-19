//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
)

func TestPaymentRepoContract_Postgres(t *testing.T) {
	repotest.RunPaymentRepoContract(t, func(*testing.T) repotest.PaymentFixture {
		return repotest.PaymentFixture{
			Users:     postgres.NewUserRepository(pool),
			Merchants: postgres.NewMerchantRepository(pool),
			Payments:  postgres.NewPaymentRequestRepository(pool),
			Settings:  postgres.NewMerchantRepository(pool),
			SetOwnerActive: func(t *testing.T, userID uuid.UUID, active bool) {
				t.Helper()
				if _, err := pool.Exec(context.Background(), `UPDATE users SET is_active = $1 WHERE id = $2`, active, userID); err != nil {
					t.Fatal(err)
				}
			},
			SetPaid: func(t *testing.T, p domain.PaymentRequest, userID uuid.UUID, at time.Time) {
				t.Helper()
				if _, err := pool.Exec(context.Background(),
					`UPDATE payment_requests SET status = 'paid', paid_at = $2, paid_by_user_id = $3 WHERE id = $1`,
					p.ID, at, userID); err != nil {
					t.Fatal(err)
				}
			},
		}
	})
}

// Scanner tidak boleh menahan checkout: invoice yang sedang dikunci tx lain dilewati (SKIP LOCKED)
// tanpa menunggu, lalu ditandai di putaran berikutnya setelah lock lepas. Tanpa SKIP LOCKED,
// ExpireDue menunggu tx pemegang lock → gagal oleh deadline 2 dtk.
func TestExpireDue_SkipsLockedRows_Postgres(t *testing.T) {
	ctx := context.Background()
	payments := postgres.NewPaymentRequestRepository(pool)
	f := repotest.PaymentFixture{Users: postgres.NewUserRepository(pool), Payments: payments}
	m, _ := f.SeedMerchant(t)
	// ExpireDue global (semua merchant, satu DB per package): `now` SEBELUM epoch contract (2001),
	// sehingga invoice pending sisa test lain tidak pernah jatuh tempo di sini dan jumlah eksak.
	now := time.Date(1999, 1, 1, 12, 0, 0, 0, time.UTC)
	locked := f.SeedPayment(t, m, now.Add(-time.Hour), domain.MinPaymentTTL)
	free := f.SeedPayment(t, m, now.Add(-2*time.Hour), domain.MinPaymentTTL)

	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	// Setara checkout T2.4 yang sedang memegang baris invoice.
	if _, err := holder.Exec(ctx, `SELECT 1 FROM payment_requests WHERE id = $1 FOR NO KEY UPDATE`, locked.ID); err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	n, err := payments.ExpireDue(runCtx, now, 10)
	if err != nil || n != 1 {
		t.Fatalf("ExpireDue saat satu baris terkunci: n=%d err=%v; want 1 tanpa menunggu", n, err)
	}
	statusOf := func(id uuid.UUID) domain.PaymentStatus {
		p, err := payments.GetByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p.Status
	}
	if statusOf(free.ID) != domain.PaymentExpired || statusOf(locked.ID) != domain.PaymentPending {
		t.Fatalf("free=%s locked=%s; want expired & pending (dilewati)", statusOf(free.ID), statusOf(locked.ID))
	}

	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := payments.ExpireDue(ctx, now, 10); err != nil || n != 1 || statusOf(locked.ID) != domain.PaymentExpired {
		t.Fatalf("putaran setelah lock lepas: n=%d err=%v status=%s", n, err, statusOf(locked.ID))
	}
}

// Urutan "paling lama lewat dulu" wajib dari ORDER BY, bukan kebetulan plan: dengan index
// parsial (expires_at) hasil sudah urut sehingga ORDER BY yang hilang tidak terlihat. Pool ini
// mematikan index scan → seq scan mengikuti urutan fisik (disisipkan terbalik dari expires_at).
func TestExpireDue_OrderIsExpiresAtNotPlan_Postgres(t *testing.T) {
	ctx := context.Background()
	cfg := pool.Config().Copy()
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["enable_indexscan"] = "off"
	cfg.ConnConfig.RuntimeParams["enable_bitmapscan"] = "off"
	cfg.ConnConfig.RuntimeParams["enable_indexonlyscan"] = "off"
	seqPool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer seqPool.Close()

	payments := postgres.NewPaymentRequestRepository(seqPool)
	f := repotest.PaymentFixture{Users: postgres.NewUserRepository(pool), Payments: payments}
	m, _ := f.SeedMerchant(t)
	now := time.Date(1998, 1, 1, 12, 0, 0, 0, time.UTC) // epoch tersendiri (lihat SkipsLockedRows)
	newer := f.SeedPayment(t, m, now.Add(-time.Hour), domain.MinPaymentTTL)
	older := f.SeedPayment(t, m, now.Add(-2*time.Hour), domain.MinPaymentTTL)

	if n, err := payments.ExpireDue(ctx, now, 1); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for id, want := range map[uuid.UUID]domain.PaymentStatus{older.ID: domain.PaymentExpired, newer.ID: domain.PaymentPending} {
		if p, err := payments.GetByID(ctx, id); err != nil || p.Status != want {
			t.Errorf("%s: status %s err %v; want %s (paling lama lewat dulu)", id, p.Status, err, want)
		}
	}
	if n, err := payments.ExpireDue(ctx, now, 10); err != nil || n != 1 {
		t.Fatalf("pengurasan: n=%d err=%v", n, err)
	}
}
