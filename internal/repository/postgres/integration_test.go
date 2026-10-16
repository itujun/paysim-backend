//go:build integration

package postgres_test

import (
	"context"
	"os"
	"testing"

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
	}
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
