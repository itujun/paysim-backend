//go:build integration

package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/postgres/pgtest"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet/wallettest"
)

// pool: satu container PostgreSQL untuk seluruh package (TestMain).
var pool *pgxpool.Pool

func TestMain(m *testing.M) { os.Exit(pgtest.Main(m, &pool)) }

// pgFixture memasang repository Postgres ASLI ke suite yang sama dengan memory. Tidak ada
// state yang perlu dibersihkan: setiap SeedWallet membuat user + wallet baru (UUIDv7 unik),
// dan setiap assertion suite hanya membaca wallet miliknya sendiri.
func pgFixture(*testing.T) repotest.WalletFixture {
	users := postgres.NewUserRepository(pool)
	return repotest.WalletFixture{
		Tx:             postgres.NewTxManager(pool),
		Wallets:        postgres.NewWalletReader(pool),
		Transactions:   postgres.NewTransactionReader(pool),
		Topups:         postgres.NewTopupRepository(pool),
		MaxConcurrency: int(pool.Config().MaxConns),
		SeedWallet: func(t *testing.T, balance domain.Money) domain.Wallet {
			t.Helper()
			ctx := context.Background()
			// Register asli (users + wallets atomik), lalu saldo awal diisi langsung — setara
			// data seed; jalur mutasi saldo yang diuji adalah milik suite, bukan seed ini.
			u := domain.User{Email: "pg-" + uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleUser}
			if err := users.CreateWithWallet(ctx, &u); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE wallets SET balance = $1::numeric / 100 WHERE user_id = $2`, int64(balance), u.ID); err != nil {
				t.Fatal(err)
			}
			w, err := postgres.NewWalletReader(pool).GetByUserID(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			return w
		},
		LedgerOf: func(t *testing.T, walletID uuid.UUID) []domain.Transaction {
			t.Helper()
			return ledgerOf(t, walletID)
		},
		SetOwnerActive: func(t *testing.T, w domain.Wallet, active bool) {
			t.Helper()
			if _, err := pool.Exec(context.Background(), `UPDATE users SET is_active = $1 WHERE id = $2`, active, w.UserID); err != nil {
				t.Fatal(err)
			}
		},
		TopupsOf: topupsOf,
		SetCreatedAt: func(t *testing.T, entryID uuid.UUID, at time.Time) {
			t.Helper()
			if _, err := pool.Exec(context.Background(), `UPDATE transactions SET created_at = $1 WHERE id = $2`, at, entryID); err != nil {
				t.Fatal(err)
			}
		},
	}
}

// topupsOf: baris topups milik wallet — cukup kolom yang diperiksa suite (status, nominal, sumber).
func topupsOf(t *testing.T, walletID uuid.UUID) []domain.Topup {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT id, wallet_id, order_id, amount::text, status, source FROM topups WHERE wallet_id = $1`, walletID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []domain.Topup
	for rows.Next() {
		var (
			tp     domain.Topup
			amount string
		)
		if err := rows.Scan(&tp.ID, &tp.WalletID, &tp.OrderID, &amount, &tp.Status, &tp.Source); err != nil {
			t.Fatal(err)
		}
		if tp.Amount, err = domain.ParseMoney(amount); err != nil {
			t.Fatal(err)
		}
		out = append(out, tp)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// ledgerOf: entri ledger wallet urut sesuai insert. created_at = clock_timestamp() saat INSERT
// (setelah wallet terkunci), id UUIDv7 memecah seri.
func ledgerOf(t *testing.T, walletID uuid.UUID) []domain.Transaction {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT id, wallet_id, type, amount::text, balance_after::text, reference_id, created_at
		FROM transactions WHERE wallet_id = $1 ORDER BY created_at, id`, walletID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []domain.Transaction
	for rows.Next() {
		var (
			e               domain.Transaction
			amount, balance string
		)
		if err := rows.Scan(&e.ID, &e.WalletID, &e.Type, &amount, &balance, &e.ReferenceID, &e.CreatedAt); err != nil {
			t.Fatal(err)
		}
		if e.Amount, err = domain.ParseMoney(amount); err != nil {
			t.Fatal(err)
		}
		if e.BalanceAfter, err = domain.ParseMoney(balance); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWalletRepoContract_Postgres(t *testing.T) {
	repotest.RunWalletRepoContract(t, pgFixture)
}

func TestTransferConcurrency_Postgres(t *testing.T) {
	wallettest.RunTransferConcurrency(t, pgFixture)
}

func TestTopupSuite_Postgres(t *testing.T) {
	wallettest.RunTopupSuite(t, pgFixture)
}

func TestHistory_Postgres(t *testing.T) {
	wallettest.RunHistorySuite(t, pgFixture)
}

func TestIdempotencySuite_Postgres(t *testing.T) {
	wallettest.RunIdempotencySuite(t, pgFixture)
}

// Urutan lock harus ditentukan ORDER BY w.id, bukan rencana planner. Tanpa ORDER BY, urutan baris
// mengikuti plan: Merge Join via wallets_user_id_key (urutan user_id, terlihat di DB lokal) atau
// Bitmap Heap Scan (urutan fisik heap, terlihat di container). Pada data register biasa keduanya
// searah dengan wallet.id (UUIDv7 dibuat berurutan) sehingga kesalahan tersembunyi — test ini
// membuat wallet.id BERLAWANAN dengan urutan user_id maupun urutan heap.
func TestLockByIDs_OrderIsWalletIDNotPlan(t *testing.T) {
	ctx := context.Background()
	f := pgFixture(t)
	older, newer := f.SeedWallet(t, 0), f.SeedWallet(t, 0) // user older < user newer
	// Wallet milik user BARU diberi ID terkecil; UPDATE juga memindahkannya ke akhir heap.
	smallest := uuid.New()
	copy(smallest[:6], make([]byte, 6))
	if _, err := pool.Exec(ctx, `UPDATE wallets SET id = $1 WHERE id = $2`, smallest, newer.ID); err != nil {
		t.Fatal(err)
	}
	err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		ws, err := r.Wallets.LockByIDs(ctx, older.ID, smallest)
		if err != nil {
			return err
		}
		if len(ws) != 2 || ws[0].ID != smallest || ws[1].ID != older.ID {
			t.Errorf("urutan lock = %v; want [%s %s] (id naik)", []uuid.UUID{ws[0].ID, ws[1].ID}, smallest, older.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Lapisan pertama anti-deadlock FK (T1.16): lock wallet FOR NO KEY UPDATE tidak bentrok dengan
// FOR KEY SHARE yang diambil INSERT baris anak ber-FK (topups/transactions) di tx lain. Dengan
// FOR UPDATE, pengunci wallet menunggu tx penyisip — separuh pola deadlock "INSERT anak lalu lock
// induk". Lapisan kedua (kunci induk sebelum INSERT anak) membuat suite konkurensi tidak bisa
// melihat perbedaan ini (mutasi FOR UPDATE tetap hijau di sana), jadi diuji langsung.
func TestLockByIDs_NotBlockedByChildInsert(t *testing.T) {
	ctx := context.Background()
	f := pgFixture(t)
	w := f.SeedWallet(t, 0)

	child, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Rollback(ctx) }()
	tp, err := domain.NewSimulatedTopup(w.ID, 10_000_00, time.Now(), uuid.Must(uuid.NewV7()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := child.Exec(ctx, `INSERT INTO topups (id, wallet_id, order_id, amount, status, source, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, 'pending', 'simulated', now(), now())`, tp.ID, w.ID, tp.OrderID); err != nil {
		t.Fatal(err)
	}

	// tx penyisip masih terbuka (memegang KEY SHARE pada baris wallet)
	lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err = f.Tx.WithinTx(lockCtx, func(ctx context.Context, r domain.Repos) error {
		_, err := r.Wallets.LockByIDs(ctx, w.ID)
		return err
	})
	if err != nil {
		t.Fatalf("LockByIDs tertahan oleh INSERT anak ber-FK di tx lain (%v) — lock wallet harus FOR NO KEY UPDATE", err)
	}
}

// Waktu Topup yang dikembalikan ke klien wajib sama dengan nilai tersimpan (presisi TIMESTAMPTZ
// = mikrodetik): response pertama (create/simulasi) identik dengan pembacaan ulang dari DB
// (GET /topups/:id, replay backstop Idempotency-Key). Waktu Go nanodetik → beda di JSON.
func TestTopupTimes_RoundTripPostgres(t *testing.T) {
	ctx := context.Background()
	f := pgFixture(t)
	w := f.SeedWallet(t, 0)
	now := time.Date(2026, 10, 16, 5, 0, 0, 123456789, time.UTC)
	tp, err := domain.NewTopup(w.ID, 50_000_00, now)
	if err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewTopupRepository(pool)
	if err := repo.Create(ctx, tp); err != nil {
		t.Fatal(err)
	}
	err = f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		if _, err := r.Topups.LockByOrderID(ctx, tp.OrderID); err != nil {
			return err
		}
		if _, err := tp.Apply(domain.TopupSuccess, now.Add(time.Second)); err != nil {
			return err
		}
		return r.Topups.UpdateStatus(ctx, tp)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetForUser(ctx, tp.ID, w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	if ts(got.CreatedAt) != ts(tp.CreatedAt) || ts(got.UpdatedAt) != ts(tp.UpdatedAt) ||
		got.SettledAt == nil || ts(*got.SettledAt) != ts(*tp.SettledAt) {
		t.Fatalf("tersimpan created=%s updated=%s settled=%v; dikembalikan created=%s updated=%s settled=%s — harus identik",
			ts(got.CreatedAt), ts(got.UpdatedAt), got.SettledAt, ts(tp.CreatedAt), ts(tp.UpdatedAt), ts(*tp.SettledAt))
	}
}
