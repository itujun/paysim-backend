// Package repotest berisi contract test yang dijalankan terhadap setiap implementasi
// repository (memory sekarang, Postgres via testcontainers di T1.18), sehingga keduanya
// terbukti berperilaku sama.
package repotest

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// WalletFixture adalah satu instance repository yang masih kosong.
type WalletFixture struct {
	Tx      domain.TxManager
	Wallets domain.WalletReader
	// SeedWallet membuat wallet baru (beserta user pemiliknya bila perlu) dengan saldo awal.
	SeedWallet func(t *testing.T, balance domain.Money) domain.Wallet
	// LedgerOf mengembalikan entri ledger milik wallet, urut sesuai insert.
	LedgerOf func(t *testing.T, walletID uuid.UUID) []domain.Transaction
	// SetOwnerActive mengubah users.is_active pemilik wallet.
	SetOwnerActive func(t *testing.T, w domain.Wallet, active bool)
	// MaxConcurrency: jumlah tx yang benar-benar bisa berjalan serentak (MaxConns pool Postgres).
	// 0 = tanpa batas (memory).
	MaxConcurrency int
}

// RequireConcurrency menggagalkan test bila fixture tidak mampu menjalankan n tx serentak.
// Pool lebih kecil dari jumlah goroutine membuat goroutine mengantre di pool, bukan berkontensi
// di row lock — suite konkurensi bisa lolos palsu saat lock hilang. Dipanggil setiap suite yang
// meluncurkan n goroutine, agar perubahan pool di pgtest kelak tidak diam-diam melemahkannya.
func (f WalletFixture) RequireConcurrency(t *testing.T, n int) {
	t.Helper()
	if f.MaxConcurrency > 0 && f.MaxConcurrency < n {
		t.Fatalf("MaxConcurrency=%d < %d goroutine: kontensi tidak mewakili row lock", f.MaxConcurrency, n)
	}
}

var errAbort = errors.New("repotest: batalkan transaksi")

// RunWalletRepoContract menguji kontrak domain.TxManager + WalletRepository + TransactionRepository.
// factory dipanggil sekali per subtest agar setiap subtest mulai dari state bersih.
func RunWalletRepoContract(t *testing.T, factory func(t *testing.T) WalletFixture) {
	ctx := context.Background()

	// debitWithEntry: satu operasi saldo lengkap (lock → Debit → UpdateBalance → Insert).
	debitWithEntry := func(ctx context.Context, r domain.Repos, id uuid.UUID, amount domain.Money) error {
		ws, err := r.Wallets.LockByIDs(ctx, id)
		if err != nil {
			return err
		}
		w := ws[0]
		if err := w.Debit(amount); err != nil {
			return err
		}
		if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
			return err
		}
		entry, err := domain.NewWalletEntry(w, domain.TransactionTransferOut, amount, domain.EntryRef{})
		if err != nil {
			return err
		}
		return r.Transactions.Insert(ctx, entry)
	}

	assertState := func(t *testing.T, f WalletFixture, w domain.Wallet, balance domain.Money, entries int) {
		t.Helper()
		got, err := f.Wallets.GetByUserID(ctx, w.UserID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Balance != balance {
			t.Errorf("saldo = %s; want %s", got.Balance, balance)
		}
		if n := len(f.LedgerOf(t, w.ID)); n != entries {
			t.Errorf("entri ledger = %d; want %d", n, entries)
		}
	}

	t.Run("GetByUserID", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 12_345)
		got, err := f.Wallets.GetByUserID(ctx, w.UserID)
		if err != nil || got.ID != w.ID || got.Balance != 12_345 {
			t.Fatalf("GetByUserID = %+v, %v; want %+v", got, err, w)
		}
		if _, err := f.Wallets.GetByUserID(ctx, uuid.Must(uuid.NewV7())); !errors.Is(err, domain.ErrWalletNotFound) {
			t.Fatalf("user tanpa wallet: err = %v; want ErrWalletNotFound", err)
		}
	})

	t.Run("OwnerActive mencerminkan users.is_active di GetByUserID & LockByIDs", func(t *testing.T) {
		f := factory(t)
		active, inactive := f.SeedWallet(t, 1), f.SeedWallet(t, 2)
		f.SetOwnerActive(t, inactive, false)

		for _, c := range []struct {
			w    domain.Wallet
			want bool
		}{{active, true}, {inactive, false}} {
			got, err := f.Wallets.GetByUserID(ctx, c.w.UserID)
			if err != nil || got.OwnerActive != c.want {
				t.Errorf("GetByUserID(%s).OwnerActive = %v, %v; want %v", c.w.ID, got.OwnerActive, err, c.want)
			}
		}
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			ws, err := r.Wallets.LockByIDs(ctx, active.ID, inactive.ID)
			if err != nil {
				return err
			}
			// Wallet milik akun nonaktif tetap terkunci & terbaca — keputusan menolak ada di usecase.
			for _, w := range ws {
				if want := w.ID == active.ID; w.OwnerActive != want {
					t.Errorf("LockByIDs: wallet %s OwnerActive = %v; want %v", w.ID, w.OwnerActive, want)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("LockByIDs urut ID naik apa pun urutan input & dedupe", func(t *testing.T) {
		f := factory(t)
		a, b, c := f.SeedWallet(t, 1), f.SeedWallet(t, 2), f.SeedWallet(t, 3)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			got, err := r.Wallets.LockByIDs(ctx, c.ID, a.ID, b.ID, c.ID, a.ID)
			if err != nil {
				return err
			}
			if len(got) != 3 {
				t.Fatalf("hasil = %d wallet; want 3 (dedupe)", len(got))
			}
			for i := 1; i < len(got); i++ {
				if bytes.Compare(got[i-1].ID[:], got[i].ID[:]) >= 0 {
					t.Fatalf("hasil tidak urut ID naik: %v", got)
				}
			}
			want := map[uuid.UUID]domain.Money{a.ID: 1, b.ID: 2, c.ID: 3}
			for _, w := range got {
				if w.Balance != want[w.ID] {
					t.Errorf("wallet %s saldo %s; want %s", w.ID, w.Balance, want[w.ID])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("LockByIDs dengan ID tidak ada → ErrWalletNotFound", func(t *testing.T) {
		f := factory(t)
		a := f.SeedWallet(t, 1)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			_, err := r.Wallets.LockByIDs(ctx, a.ID, uuid.Must(uuid.NewV7()))
			return err
		})
		if !errors.Is(err, domain.ErrWalletNotFound) {
			t.Fatalf("err = %v; want ErrWalletNotFound", err)
		}
	})

	t.Run("UpdateBalance ID tidak ada → ErrWalletNotFound", func(t *testing.T) {
		f := factory(t)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			return r.Wallets.UpdateBalance(ctx, uuid.Must(uuid.NewV7()), 1)
		})
		if !errors.Is(err, domain.ErrWalletNotFound) {
			t.Fatalf("err = %v; want ErrWalletNotFound", err)
		}
	})

	t.Run("UpdateBalance negatif ditolak (CHECK balance >= 0)", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 100)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			return r.Wallets.UpdateBalance(ctx, w.ID, -1)
		})
		if err == nil {
			t.Fatal("saldo negatif harus ditolak")
		}
		assertState(t, f, w, 100, 0)
	})

	t.Run("commit menyimpan saldo & ledger dengan balance_after", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		ref := uuid.Must(uuid.NewV7())
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			ws, err := r.Wallets.LockByIDs(ctx, w.ID)
			if err != nil {
				return err
			}
			locked := ws[0]
			if err := locked.Credit(2_500); err != nil {
				return err
			}
			if err := r.Wallets.UpdateBalance(ctx, locked.ID, locked.Balance); err != nil {
				return err
			}
			entry, err := domain.NewWalletEntry(locked, domain.TransactionTopupSimulated, 2_500, domain.EntryRef{ReferenceID: &ref})
			if err != nil {
				return err
			}
			return r.Transactions.Insert(ctx, entry)
		})
		if err != nil {
			t.Fatal(err)
		}
		assertState(t, f, w, 12_500, 1)
		e := f.LedgerOf(t, w.ID)[0]
		if e.ID == uuid.Nil || e.Type != domain.TransactionTopupSimulated || e.Amount != 2_500 ||
			e.BalanceAfter != 12_500 || e.ReferenceID == nil || *e.ReferenceID != ref || e.MerchantID != nil {
			t.Errorf("entri tidak sesuai: %+v", e)
		}
	})

	t.Run("fn error → rollback saldo & ledger", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			if err := debitWithEntry(ctx, r, w.ID, 4_000); err != nil {
				return err
			}
			return errAbort
		})
		if !errors.Is(err, errAbort) {
			t.Fatalf("err = %v; want error dari fn diteruskan apa adanya", err)
		}
		assertState(t, f, w, 10_000, 0)
	})

	t.Run("insert ledger gagal di tengah → seluruh tx batal", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			if err := debitWithEntry(ctx, r, w.ID, 4_000); err != nil {
				return err
			}
			return r.Transactions.Insert(ctx, domain.Transaction{Type: domain.TransactionTopup, Amount: 1}) // tanpa pemilik
		})
		if !errors.Is(err, domain.ErrInvalidTransaction) {
			t.Fatalf("err = %v; want ErrInvalidTransaction", err)
		}
		assertState(t, f, w, 10_000, 0)
	})

	t.Run("insert ledger ke wallet tidak ada ditolak (FK)", func(t *testing.T) {
		f := factory(t)
		err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			ghost := domain.Wallet{ID: uuid.Must(uuid.NewV7()), Balance: 1}
			entry, err := domain.NewWalletEntry(ghost, domain.TransactionTopup, 1, domain.EntryRef{})
			if err != nil {
				return err
			}
			return r.Transactions.Insert(ctx, entry)
		})
		if err == nil {
			t.Fatal("entri untuk wallet yang tidak ada harus ditolak")
		}
	})

	t.Run("panic di fn → rollback & panic diteruskan", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("panic harus diteruskan ke pemanggil")
				}
			}()
			_ = f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
				if err := debitWithEntry(ctx, r, w.ID, 4_000); err != nil {
					return err
				}
				panic("boom")
			})
		}()
		assertState(t, f, w, 10_000, 0)
	})

	t.Run("ctx batal sebelum tx → error context.Canceled, tidak ada perubahan", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		err := f.Tx.WithinTx(canceled, func(ctx context.Context, r domain.Repos) error {
			return debitWithEntry(ctx, r, w.ID, 4_000)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
		assertState(t, f, w, 10_000, 0)
	})

	t.Run("Repos tidak bisa dipakai setelah WithinTx selesai", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 10_000)
		var leaked domain.Repos
		if err := f.Tx.WithinTx(ctx, func(_ context.Context, r domain.Repos) error {
			leaked = r
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := leaked.Wallets.UpdateBalance(ctx, w.ID, 0); err == nil {
			t.Fatal("UpdateBalance lewat Repos bocor harus gagal")
		}
		assertState(t, f, w, 10_000, 0)
	})

	t.Run("lock wallet menahan tx kedua sampai tx pertama commit", func(t *testing.T) {
		testLockBlocksSecondTx(t, factory(t))
	})

	t.Run("debit serentak dari saldo sama tidak pernah overdraft", func(t *testing.T) {
		const n, amount = 20, 1_000
		f := factory(t)
		f.RequireConcurrency(t, n)
		w := f.SeedWallet(t, 15*amount) // cukup untuk 15 dari 20
		var (
			wg                      sync.WaitGroup
			mu                      sync.Mutex
			ok, insufficient, other int
		)
		for range n {
			wg.Go(func() {
				err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
					return debitWithEntry(ctx, r, w.ID, amount)
				})
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ok++
				case errors.Is(err, domain.ErrInsufficientBalance):
					insufficient++
				default:
					other++
					t.Errorf("error tak terduga: %v", err)
				}
			})
		}
		wg.Wait()
		if ok != 15 || insufficient != 5 || other != 0 {
			t.Fatalf("sukses=%d saldo-kurang=%d lain=%d; want 15/5/0", ok, insufficient, other)
		}
		assertState(t, f, w, 0, 15)
		for i, e := range f.LedgerOf(t, w.ID) {
			if want := domain.Money(15-i-1) * amount; e.BalanceAfter != want {
				t.Errorf("entri #%d balance_after = %s; want %s (snapshot harus berurutan)", i, e.BalanceAfter, want)
			}
		}
	})
}

// blockWindow: lama B harus tetap tertahan selama A memegang lock. Bukan sinkronisasi (urutan
// dijamin channel) — hanya batas berapa lama "B belum selesai" dianggap bukti tertahan.
const blockWindow = 300 * time.Millisecond

// testLockBlocksSecondTx memaksa dua tx overlap lewat channel, bukan timing goroutine acak:
// A mengunci wallet, menaikkan saldo, lalu menahan tx; B mengunci wallet yang sama → harus
// BLOCK sampai A commit, lalu membaca saldo hasil A (bukan snapshot basi). Gagal deterministik
// bila lock baris hilang, berapa pun ukuran pool.
func testLockBlocksSecondTx(t *testing.T, f WalletFixture) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	w := f.SeedWallet(t, 100_00)

	aLocked, releaseA, bDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseA) })
	defer release() // t.Fatal pun melepas A: tx menggantung menahan koneksi/mutex subtest lain

	var aErr, bErr error
	var bSaw domain.Money
	aDone := make(chan struct{})
	go func() { // A
		defer close(aDone)
		aErr = f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			ws, err := r.Wallets.LockByIDs(ctx, w.ID)
			if err == nil {
				err = ws[0].Credit(1_00)
			}
			if err == nil {
				err = r.Wallets.UpdateBalance(ctx, w.ID, ws[0].Balance)
			}
			close(aLocked)
			<-releaseA
			return err
		})
	}()
	<-aLocked

	go func() { // B
		defer close(bDone)
		bErr = f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			ws, err := r.Wallets.LockByIDs(ctx, w.ID)
			if err == nil {
				bSaw = ws[0].Balance
			}
			return err
		})
	}()

	select {
	case <-bDone:
		t.Fatalf("B selesai saat A masih memegang lock (err=%v, saldo=%s) → lock tidak bekerja", bErr, bSaw)
	case <-time.After(blockWindow):
	}
	release()
	<-aDone
	<-bDone
	if aErr != nil || bErr != nil {
		t.Fatalf("A err=%v, B err=%v", aErr, bErr)
	}
	if bSaw != 101_00 {
		t.Errorf("B membaca saldo %s; want 101.00 (hasil commit A, bukan snapshot sebelum A)", bSaw)
	}
}
