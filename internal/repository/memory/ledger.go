package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// Ledger menyimpan wallet + entri ledger dan mengimplementasikan domain.TxManager.
//
// Mutex global menggantikan FOR UPDATE: satu WithinTx berjalan eksklusif terhadap seluruh
// data (lebih ketat dari Postgres yang hanya mengunci baris terkait), dan GetByUserID di luar
// transaksi menunggu tx yang sedang berjalan. Rollback = mengembalikan snapshot.
//
// Karena mutex global tidak bisa deadlock, urutan lock diperiksa eksplisit: di dalam satu tx,
// LockByIDs yang mengunci wallet BARU ber-ID ≤ wallet yang sudah dikunci ditolak
// (errLockOrder) — di Postgres pola itu berpotensi deadlock dengan tx berlawanan arah.
type Ledger struct {
	mu      sync.Mutex
	wallets map[uuid.UUID]domain.Wallet
	entries []domain.Transaction // append-only, urut sesuai insert
	topups  map[uuid.UUID]domain.Topup
}

var (
	_ domain.TxManager    = (*Ledger)(nil)
	_ domain.WalletReader = (*Ledger)(nil)

	errTxClosed        = errors.New("memory: transaksi sudah selesai")
	errNegativeBalance = errors.New("memory: melanggar CHECK (balance >= 0)")
	errWalletFK        = errors.New("memory: melanggar FK transactions.wallet_id")
	errLockOrder       = errors.New("memory: lock wallet di luar urutan kanonik (potensi deadlock di Postgres)")
)

func NewLedger() *Ledger {
	return &Ledger{wallets: map[uuid.UUID]domain.Wallet{}, topups: map[uuid.UUID]domain.Topup{}}
}

func (l *Ledger) WithinTx(ctx context.Context, fn func(ctx context.Context, r domain.Repos) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("memory: begin tx: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	snapWallets, snapEntries, snapTopups := maps.Clone(l.wallets), len(l.entries), maps.Clone(l.topups)
	s := &txScope{l: l}
	committed := false
	// defer (bukan cek setelah fn) agar panic di fn juga me-rollback; panic tetap diteruskan.
	defer func() {
		s.closed.Store(true)
		if !committed {
			l.wallets, l.entries, l.topups = snapWallets, l.entries[:snapEntries], snapTopups
		}
	}()

	if err := fn(ctx, domain.Repos{Wallets: s, Transactions: s, Topups: s}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil { // setara COMMIT pgx yang gagal karena ctx batal
		return fmt.Errorf("memory: commit tx: %w", err)
	}
	committed = true
	return nil
}

func (l *Ledger) GetByUserID(_ context.Context, userID uuid.UUID) (domain.Wallet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.walletOf(userID)
}

// walletOf: pemanggil memegang mu.
func (l *Ledger) walletOf(userID uuid.UUID) (domain.Wallet, error) {
	for _, w := range l.wallets {
		if w.UserID == userID {
			return w, nil
		}
	}
	return domain.Wallet{}, domain.ErrWalletNotFound
}

// txScope adalah Repos milik satu WithinTx. Selama tx berjalan mu sudah dipegang WithinTx,
// jadi method di sini tidak mengunci lagi. Setelah tx selesai semua method gagal (setara
// pgx.ErrTxClosed), sehingga Repos yang "bocor" keluar dari fn tidak bisa mengubah data.
type txScope struct {
	l      *Ledger
	closed atomic.Bool
	locked map[uuid.UUID]bool // wallet yang sudah dikunci tx ini
	maxID  uuid.UUID          // ID terbesar yang sudah dikunci (urutan LockOrder)
}

var (
	_ domain.WalletRepository            = (*txScope)(nil)
	_ domain.TransactionRepository       = (*txScope)(nil)
	_ domain.TopupNotificationRepository = (*txScope)(nil)
)

func (s *txScope) GetByUserID(_ context.Context, userID uuid.UUID) (domain.Wallet, error) {
	if s.closed.Load() {
		return domain.Wallet{}, errTxClosed
	}
	return s.l.walletOf(userID)
}

func (s *txScope) LockByIDs(_ context.Context, ids ...uuid.UUID) ([]domain.Wallet, error) {
	if s.closed.Load() {
		return nil, errTxClosed
	}
	ids = domain.LockOrder(ids...)
	out := make([]domain.Wallet, 0, len(ids))
	for _, id := range ids {
		w, ok := s.l.wallets[id]
		if !ok {
			return nil, domain.ErrWalletNotFound
		}
		out = append(out, w)
	}
	for _, id := range ids {
		if s.locked[id] {
			continue // FOR UPDATE ulang pada baris yang sama tidak menunggu
		}
		if len(s.locked) > 0 && bytes.Compare(id[:], s.maxID[:]) <= 0 {
			return nil, fmt.Errorf("%w: %s setelah %s", errLockOrder, id, s.maxID)
		}
		if s.locked == nil {
			s.locked = map[uuid.UUID]bool{}
		}
		s.locked[id], s.maxID = true, id
	}
	return out, nil
}

func (s *txScope) UpdateBalance(_ context.Context, id uuid.UUID, newBalance domain.Money) error {
	if s.closed.Load() {
		return errTxClosed
	}
	w, ok := s.l.wallets[id]
	if !ok {
		return domain.ErrWalletNotFound
	}
	if newBalance < 0 {
		return errNegativeBalance
	}
	w.Balance, w.UpdatedAt = newBalance, time.Now()
	s.l.wallets[id] = w
	return nil
}

// Insert meniru CHECK constraint (lewat Validate) & FK wallet_id. FK merchant_id tidak
// diperiksa: Ledger tidak menyimpan merchant.
func (s *txScope) Insert(_ context.Context, t domain.Transaction) error {
	if s.closed.Load() {
		return errTxClosed
	}
	if err := t.Validate(); err != nil {
		return err
	}
	if t.WalletID != nil {
		if _, ok := s.l.wallets[*t.WalletID]; !ok {
			return errWalletFK
		}
	}
	t.ID, t.CreatedAt = uuid.Must(uuid.NewV7()), time.Now()
	s.l.entries = append(s.l.entries, t)
	return nil
}

// ---- Helper khusus test (setara INSERT/SELECT manual di DB) ----

// AddWallet membuat wallet untuk userID dengan saldo awal.
func (l *Ledger) AddWallet(userID uuid.UUID, balance domain.Money) domain.Wallet {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	w := domain.Wallet{ID: uuid.Must(uuid.NewV7()), UserID: userID, Balance: balance, OwnerActive: true, CreatedAt: now, UpdatedAt: now}
	l.wallets[w.ID] = w
	return w
}

// SetOwnerActive meniru UPDATE users.is_active pemilik wallet (no-op jika user tak punya wallet).
func (l *Ledger) SetOwnerActive(userID uuid.UUID, active bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w, err := l.walletOf(userID); err == nil {
		w.OwnerActive = active
		l.wallets[w.ID] = w
	}
}

// EntriesOf mengembalikan entri ledger milik wallet, urut sesuai insert.
func (l *Ledger) EntriesOf(walletID uuid.UUID) []domain.Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(l.entries), func(t domain.Transaction) bool {
		return t.WalletID == nil || *t.WalletID != walletID
	})
}
