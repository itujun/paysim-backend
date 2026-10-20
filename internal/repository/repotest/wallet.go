// Package repotest berisi contract test yang dijalankan terhadap setiap implementasi
// repository (memory dan Postgres via testcontainers), sehingga keduanya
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
	Tx           domain.TxManager
	Wallets      domain.WalletReader
	Transactions domain.TransactionReader // riwayat (wallettest)
	Topups       domain.TopupRepository   // top-up di luar tx: seed top-up pending lewat CreateTopup
	// SeedWallet membuat wallet baru (beserta user pemiliknya bila perlu) dengan saldo awal.
	SeedWallet func(t *testing.T, balance domain.Money) domain.Wallet
	// LedgerOf mengembalikan entri ledger milik wallet, urut sesuai insert.
	LedgerOf func(t *testing.T, walletID uuid.UUID) []domain.Transaction
	// SetOwnerActive mengubah users.is_active pemilik wallet.
	SetOwnerActive func(t *testing.T, w domain.Wallet, active bool)
	// TopupsOf mengembalikan semua baris topups milik wallet (urutan bebas).
	TopupsOf func(t *testing.T, walletID uuid.UUID) []domain.Topup
	// SetCreatedAt mengubah created_at entri ledger (uji pemecah seri created_at kembar).
	SetCreatedAt func(t *testing.T, entryID uuid.UUID, at time.Time)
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

	// Transisi di luar tx bersyarat status pending: timeout Snap yang terlambat (MarkFailed)
	// tidak boleh menggagalkan top-up yang sudah sukses — saldonya sudah dikredit.
	t.Run("AttachPayment & MarkFailed hanya mengubah top-up pending", func(t *testing.T) {
		f := factory(t)
		w := f.SeedWallet(t, 0)
		seed := func() domain.Topup {
			t.Helper()
			tp, err := domain.NewTopup(w.ID, 50_000_00, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Topups.Create(ctx, tp); err != nil {
				t.Fatal(err)
			}
			return tp
		}
		read := func(id uuid.UUID) domain.Topup {
			t.Helper()
			tp, err := f.Topups.GetForUser(ctx, id, w.UserID)
			if err != nil {
				t.Fatal(err)
			}
			return tp
		}
		pay := domain.GatewayPayment{Token: "tok-1", RedirectURL: "https://pay.test/1"}

		pending := seed()
		if err := f.Topups.AttachPayment(ctx, pending.ID, pay); err != nil {
			t.Fatal(err)
		}
		if got := read(pending.ID); got.SnapToken == nil || *got.SnapToken != pay.Token ||
			got.RedirectURL == nil || *got.RedirectURL != pay.RedirectURL || got.Status != domain.TopupPending {
			t.Errorf("setelah AttachPayment = %+v", got)
		}
		if err := f.Topups.MarkFailed(ctx, pending.ID); err != nil {
			t.Fatal(err)
		}
		if got := read(pending.ID); got.Status != domain.TopupFailed {
			t.Errorf("status setelah MarkFailed = %s", got.Status)
		}
		if err := f.Topups.MarkFailed(ctx, pending.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("MarkFailed kedua: %v; want ErrNotFound", err)
		}
		if err := f.Topups.AttachPayment(ctx, pending.ID, pay); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("AttachPayment ke top-up failed: %v; want ErrNotFound", err)
		}

		success := seed()
		if err := f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			tp, err := r.Topups.LockByOrderID(ctx, success.OrderID)
			if err != nil {
				return err
			}
			if _, err := tp.Apply(domain.TopupSuccess, time.Now()); err != nil {
				return err
			}
			return r.Topups.UpdateStatus(ctx, tp)
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.Topups.MarkFailed(ctx, success.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("MarkFailed top-up success: %v; want ErrNotFound", err)
		}
		if err := f.Topups.AttachPayment(ctx, success.ID, pay); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("AttachPayment top-up success: %v; want ErrNotFound", err)
		}
		if got := read(success.ID); got.Status != domain.TopupSuccess || got.SettledAt == nil || got.SnapToken != nil {
			t.Errorf("top-up success berubah = %+v", got)
		}

		unknown := uuid.Must(uuid.NewV7())
		if err := f.Topups.MarkFailed(ctx, unknown); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("MarkFailed ID asing: %v", err)
		}
		if err := f.Topups.AttachPayment(ctx, unknown, pay); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("AttachPayment ID asing: %v", err)
		}
	})

	t.Run("created_at ledger = waktu INSERT, bukan waktu mulai tx", func(t *testing.T) {
		testCreatedAtIsInsertTime(t, factory(t))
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

// blockWindow: lama tx kedua harus tetap tertahan selama tx pertama memegang lock. Bukan
// sinkronisasi (urutan dijamin channel) — hanya batas berapa lama "belum selesai" dianggap bukti
// tertahan.
const blockWindow = 300 * time.Millisecond

// RequireBlocks memaksa dua tx overlap lewat channel, bukan timing goroutine acak: tx A
// menjalankan hold lalu menahan tx; tx B menjalankan contend → wajib BELUM selesai selama A
// tertahan, lalu selesai setelah A commit. Gagal deterministik bila lock baris hilang, berapa pun
// ukuran pool. Pemeriksaan isi (mis. B membaca hasil commit A) dilakukan pemanggil lewat closure.
func RequireBlocks(t *testing.T, tx domain.TxManager, hold, contend func(ctx context.Context, r domain.Repos) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	aLocked, releaseA := make(chan struct{}), make(chan struct{})
	aDone, bDone := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseA) })
	defer release() // t.Fatal pun melepas A: tx menggantung menahan koneksi/mutex subtest lain

	var aErr, bErr error
	go func() {
		defer close(aDone)
		aErr = tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			err := hold(ctx, r)
			close(aLocked)
			<-releaseA
			return err
		})
	}()
	<-aLocked
	go func() {
		defer close(bDone)
		bErr = tx.WithinTx(ctx, contend)
	}()

	select {
	case <-bDone:
		t.Fatalf("tx kedua selesai (err=%v) saat tx pertama masih memegang lock → lock tidak bekerja", bErr)
	case <-time.After(blockWindow):
	}
	release()
	<-aDone
	<-bDone
	if aErr != nil || bErr != nil {
		t.Fatalf("tx pertama err=%v, tx kedua err=%v", aErr, bErr)
	}
}

// creditWithEntry: Credit + UpdateBalance + entri ledger topup_simulated untuk wallet terkunci.
func creditWithEntry(ctx context.Context, r domain.Repos, id uuid.UUID, amount domain.Money) (domain.Wallet, error) {
	ws, err := r.Wallets.LockByIDs(ctx, id)
	if err != nil {
		return domain.Wallet{}, err
	}
	w := ws[0]
	if err := w.Credit(amount); err != nil {
		return w, err
	}
	if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
		return w, err
	}
	entry, err := domain.NewWalletEntry(w, domain.TransactionTopupSimulated, amount, domain.EntryRef{})
	if err != nil {
		return w, err
	}
	return w, r.Transactions.Insert(ctx, entry)
}

// testLockBlocksSecondTx: A mengunci wallet dan menaikkan saldo lalu menahan tx; B mengunci wallet
// yang sama → tertahan sampai A commit, lalu membaca saldo hasil A (bukan snapshot basi).
func testLockBlocksSecondTx(t *testing.T, f WalletFixture) {
	w := f.SeedWallet(t, 100_00)
	var bSaw domain.Money
	RequireBlocks(t, f.Tx,
		func(ctx context.Context, r domain.Repos) error {
			_, err := creditWithEntry(ctx, r, w.ID, 1_00)
			return err
		},
		func(ctx context.Context, r domain.Repos) error {
			ws, err := r.Wallets.LockByIDs(ctx, w.ID)
			if err == nil {
				bSaw = ws[0].Balance
			}
			return err
		})
	if bSaw != 101_00 {
		t.Errorf("tx kedua membaca saldo %s; want 101.00 (hasil commit tx pertama, bukan snapshot sebelumnya)", bSaw)
	}
}

// testCreatedAtIsInsertTime: created_at ledger wajib waktu INSERT (clock_timestamp), bukan waktu
// MULAI tx (now()). B memulai tx lebih dulu, lalu menunggu A (mulai belakangan) selesai mengkredit
// wallet yang sama; B mengkredit sesudahnya → balance_after B lebih besar, sehingga created_at B
// juga harus lebih besar. Dengan now(), created_at B = awal tx B < created_at A → riwayat terbalik.
// Deterministik: urutan dipaksa channel. Di memory WithinTx menyerialkan semua tx (A tertahan
// mutex), jadi B berhenti menunggu setelah blockWindow dan mengkredit lebih dulu — invarian sama.
func testCreatedAtIsInsertTime(t *testing.T, f WalletFixture) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	w := f.SeedWallet(t, 0)

	bStarted, aDone := make(chan struct{}), make(chan struct{})
	var aErr error
	bErr := make(chan error, 1)
	go func() {
		bErr <- f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			close(bStarted) // tx B sudah BEGIN: now() milik B kini tetap
			select {
			case <-aDone:
			case <-time.After(blockWindow):
			}
			_, err := creditWithEntry(ctx, r, w.ID, 2_00)
			return err
		})
	}()
	<-bStarted
	go func() {
		defer close(aDone)
		aErr = f.Tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
			_, err := creditWithEntry(ctx, r, w.ID, 1_00)
			return err
		})
	}()
	if err := <-bErr; err != nil {
		t.Fatal(err)
	}
	<-aDone
	if aErr != nil {
		t.Fatal(aErr)
	}

	// LedgerOf urut (created_at, id) — urutan yang sama dengan riwayat (dibalik).
	entries := f.LedgerOf(t, w.ID)
	if len(entries) != 2 {
		t.Fatalf("entri = %d; want 2", len(entries))
	}
	if entries[0].BalanceAfter >= entries[1].BalanceAfter || entries[1].CreatedAt.Before(entries[0].CreatedAt) {
		t.Errorf("urutan created_at tidak mengikuti urutan insert: [%s @%s] lalu [%s @%s]",
			entries[0].BalanceAfter, entries[0].CreatedAt.Format(time.RFC3339Nano),
			entries[1].BalanceAfter, entries[1].CreatedAt.Format(time.RFC3339Nano))
	}
}
