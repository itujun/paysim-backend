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
	// merchants & payments: setara tabel merchants / payment_requests (key = id baris).
	merchants map[uuid.UUID]domain.Merchant
	payments  map[uuid.UUID]domain.PaymentRequest
	webhooks  map[uuid.UUID]domain.WebhookLog // outbox webhook_logs
	refunds   map[uuid.UUID]domain.Refund
	fault     fault // dipegang mu, sama dengan data
}

// fault: panggilan repo ke-at (termasuk COMMIT; 1-based, dihitung sejak FailCall, lintas tx) di dalam tx gagal
// dengan err — sekali saja. at = 0 → mati.
type fault struct {
	at, calls int
	err       error
	fired     bool
}

var (
	_ domain.TxManager         = (*Ledger)(nil)
	_ domain.WalletReader      = (*Ledger)(nil)
	_ domain.TransactionReader = (*Ledger)(nil)

	errTxClosed        = errors.New("memory: transaksi sudah selesai")
	errNegativeBalance = errors.New("memory: melanggar CHECK (balance >= 0)")
	errWalletFK        = errors.New("memory: melanggar FK transactions.wallet_id")
	errLockOrder       = errors.New("memory: lock wallet di luar urutan kanonik (potensi deadlock di Postgres)")
)

func NewLedger() *Ledger {
	return &Ledger{
		wallets: map[uuid.UUID]domain.Wallet{}, topups: map[uuid.UUID]domain.Topup{},
		merchants: map[uuid.UUID]domain.Merchant{}, payments: map[uuid.UUID]domain.PaymentRequest{},
		webhooks: map[uuid.UUID]domain.WebhookLog{}, refunds: map[uuid.UUID]domain.Refund{},
	}
}

func (l *Ledger) WithinTx(ctx context.Context, fn func(ctx context.Context, r domain.Repos) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("memory: begin tx: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	snapWallets, snapEntries, snapTopups := maps.Clone(l.wallets), len(l.entries), maps.Clone(l.topups)
	snapMerchants, snapPayments, snapWebhooks := maps.Clone(l.merchants), maps.Clone(l.payments), maps.Clone(l.webhooks)
	snapRefunds := maps.Clone(l.refunds)
	s := &txScope{l: l}
	committed := false
	// defer (bukan cek setelah fn) agar panic di fn juga me-rollback; panic tetap diteruskan.
	defer func() {
		s.closed.Store(true)
		if !committed {
			l.wallets, l.entries, l.topups = snapWallets, l.entries[:snapEntries], snapTopups
			l.merchants, l.payments, l.webhooks, l.refunds = snapMerchants, snapPayments, snapWebhooks, snapRefunds
		}
	}()

	if err := fn(ctx, domain.Repos{Wallets: s, Transactions: s, Topups: s, Payments: paymentScope{s}, Merchants: merchantScope{s},
		Webhooks: webhookScope{s}, Refunds: refundScope{s}}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil { // setara COMMIT pgx yang gagal karena ctx batal
		return fmt.Errorf("memory: commit tx: %w", err)
	}
	// COMMIT juga satu langkah yang bisa gagal (koneksi putus): tanpa ini langkah terakhir fn
	// (mis. Enqueue outbox) tidak pernah diuji ikut rollback.
	if err := s.enter(); err != nil {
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

// ListByWallet meniru ListWalletTransactions: filter, urut (created_at, id) DESC, keyset, limit,
// dan lawan transaksi transfer dari baris pasangan (reference_id sama, wallet lain).
func (l *Ledger) ListByWallet(ctx context.Context, walletID uuid.UUID, f domain.TransactionFilter) ([]domain.WalletTransaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.WalletTransaction
	for _, t := range l.entries {
		if t.WalletID == nil || *t.WalletID != walletID ||
			(len(f.Types) > 0 && !slices.Contains(f.Types, t.Type)) ||
			(f.From != nil && t.CreatedAt.Before(*f.From)) ||
			(f.To != nil && !t.CreatedAt.Before(*f.To)) ||
			(f.After != nil && compareKey(t.CreatedAt, t.ID, f.After.CreatedAt, f.After.ID) >= 0) {
			continue
		}
		out = append(out, domain.WalletTransaction{Transaction: t, CounterpartyWalletID: l.counterparty(t)})
	}
	slices.SortFunc(out, func(a, b domain.WalletTransaction) int { return compareKey(b.CreatedAt, b.ID, a.CreatedAt, a.ID) })
	if len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// compareKey membandingkan (created_at, id) seperti row comparison Postgres (uuid = memcmp).
func compareKey(at1 time.Time, id1 uuid.UUID, at2 time.Time, id2 uuid.UUID) int {
	if c := at1.Compare(at2); c != 0 {
		return c
	}
	return bytes.Compare(id1[:], id2[:])
}

// counterparty: pemanggil memegang mu.
func (l *Ledger) counterparty(t domain.Transaction) *uuid.UUID {
	isTransfer := func(typ domain.TransactionType) bool {
		return typ == domain.TransactionTransferIn || typ == domain.TransactionTransferOut
	}
	if !isTransfer(t.Type) || t.ReferenceID == nil {
		return nil
	}
	for _, p := range l.entries {
		if isTransfer(p.Type) && p.ReferenceID != nil && *p.ReferenceID == *t.ReferenceID &&
			p.WalletID != nil && *p.WalletID != *t.WalletID {
			return new(*p.WalletID)
		}
	}
	return nil
}

// txScope adalah Repos milik satu WithinTx. Selama tx berjalan mu sudah dipegang WithinTx,
// jadi method di sini tidak mengunci lagi. Setelah tx selesai semua method gagal (setara
// pgx.ErrTxClosed), sehingga Repos yang "bocor" keluar dari fn tidak bisa mengubah data.
type txScope struct {
	l      *Ledger
	closed atomic.Bool
	locked map[uuid.UUID]bool // wallet yang sudah dikunci tx ini
	maxID  uuid.UUID          // ID terbesar yang sudah dikunci (urutan LockOrder)
	// Jalur invoice: urutan kanonik payment_requests → wallets → merchants (lockRank). Lock
	// ber-rank lebih rendah setelah rank lebih tinggi ditolak (errLockOrder) — di Postgres pola
	// itu berpotensi deadlock dengan checkout/refund lain.
	maxRank         lockRank
	lockedPayments  map[uuid.UUID]bool
	lockedMerchants map[uuid.UUID]bool
}

type lockRank int

const (
	rankPayment lockRank = iota + 1
	rankWallet
	rankMerchant
)

// enter dipanggil di awal setiap method Repos tx: tx yang sudah selesai → errTxClosed, lalu
// fault yang dijadwalkan FailCall. Satu titik masuk → method baru otomatis ikut terjangkau fault.
func (s *txScope) enter() error {
	if s.closed.Load() {
		return errTxClosed
	}
	f := &s.l.fault
	if f.at == 0 || f.fired {
		return nil
	}
	f.calls++
	if f.calls == f.at {
		f.fired = true
		return f.err
	}
	return nil
}

// FailCall menjadwalkan panggilan repo ke-n di dalam tx (COMMIT ikut dihitung sebagai satu langkah) (dihitung mulai sekarang) gagal dengan
// err, untuk menguji rollback di setiap langkah (faulttest.Run). n = 0 mematikan.
func (l *Ledger) FailCall(n int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fault = fault{at: n, err: err}
}

// FaultFired: fault terakhir sudah dipicu. Operasi yang sukses padahal fault terpicu = error ditelan.
func (l *Ledger) FaultFired() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fault.fired
}

// State adalah salinan seluruh isi Ledger untuk membandingkan sebelum/sesudah operasi.
type State struct {
	Wallets   map[uuid.UUID]domain.Wallet
	Entries   []domain.Transaction
	Topups    map[uuid.UUID]domain.Topup
	Merchants map[uuid.UUID]domain.Merchant
	Payments  map[uuid.UUID]domain.PaymentRequest
	Webhooks  map[uuid.UUID]domain.WebhookLog
	Refunds   map[uuid.UUID]domain.Refund
}

func (l *Ledger) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	var entries []domain.Transaction // rollback memotong ke entries[:0] (non-nil): "kosong" selalu nil
	if len(l.entries) > 0 {
		entries = slices.Clone(l.entries)
	}
	return State{
		Wallets: maps.Clone(l.wallets), Entries: entries, Topups: maps.Clone(l.topups),
		Merchants: maps.Clone(l.merchants), Payments: maps.Clone(l.payments),
		Webhooks: maps.Clone(l.webhooks), Refunds: maps.Clone(l.refunds),
	}
}

// takeRank mencatat lock ber-rank r; error bila tx ini sudah memegang lock ber-rank lebih tinggi.
func (s *txScope) takeRank(r lockRank, what string) error {
	if r < s.maxRank {
		return fmt.Errorf("%w: %s setelah lock ber-urutan lebih tinggi (payment_requests → wallets → merchants)", errLockOrder, what)
	}
	s.maxRank = r
	return nil
}

var (
	_ domain.WalletRepository      = (*txScope)(nil)
	_ domain.TransactionRepository = (*txScope)(nil)
	_ domain.TopupTxRepository     = (*txScope)(nil)
)

func (s *txScope) GetByUserID(_ context.Context, userID uuid.UUID) (domain.Wallet, error) {
	if err := s.enter(); err != nil {
		return domain.Wallet{}, err
	}
	return s.l.walletOf(userID)
}

func (s *txScope) LockByIDs(_ context.Context, ids ...uuid.UUID) ([]domain.Wallet, error) {
	if err := s.enter(); err != nil {
		return nil, err
	}
	ids = domain.LockOrder(ids...)
	if err := s.takeRank(rankWallet, "lock wallet"); err != nil {
		return nil, err
	}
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
	if err := s.enter(); err != nil {
		return err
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

// Insert meniru CHECK constraint (lewat Validate), FK wallet_id/merchant_id/payment_request_id,
// dan UNIQUE parsial (payment_request_id, type).
func (s *txScope) Insert(_ context.Context, t domain.Transaction) error {
	if err := s.enter(); err != nil {
		return err
	}
	if err := t.Validate(); err != nil {
		return err
	}
	if t.WalletID != nil {
		if _, ok := s.l.wallets[*t.WalletID]; !ok {
			return errWalletFK
		}
	}
	if err := s.checkInvoiceEntry(t); err != nil {
		return err
	}
	// Presisi mikrodetik seperti TIMESTAMPTZ: entri beruntun bisa ber-created_at sama, sehingga
	// pemecah seri (id) di pagination ikut teruji.
	t.ID, t.CreatedAt = uuid.Must(uuid.NewV7()), time.Now().Truncate(time.Microsecond)
	s.l.entries = append(s.l.entries, t)
	return nil
}

func (s *txScope) FindByReference(_ context.Context, walletID uuid.UUID, typ domain.TransactionType, ref uuid.UUID) (domain.Transaction, error) {
	if err := s.enter(); err != nil {
		return domain.Transaction{}, err
	}
	for _, t := range s.l.entries {
		if t.WalletID != nil && *t.WalletID == walletID && t.Type == typ && t.ReferenceID != nil && *t.ReferenceID == ref {
			return t, nil
		}
	}
	return domain.Transaction{}, fmt.Errorf("memory: transaction reference %s: %w", ref, domain.ErrNotFound)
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

// SetOwnerActive meniru UPDATE users.is_active pemilik wallet / merchant (no-op jika user tak
// punya keduanya) — setara JOIN users di query wallet & merchant Postgres.
func (l *Ledger) SetOwnerActive(userID uuid.UUID, active bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w, err := l.walletOf(userID); err == nil {
		w.OwnerActive = active
		l.wallets[w.ID] = w
	}
	if m, err := l.merchantOf(userID); err == nil {
		m.OwnerActive = active
		l.merchants[m.ID] = m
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

// SetCreatedAt meniru UPDATE transactions.created_at (mis. memaksa created_at kembar untuk
// menguji pemecah seri pagination). No-op jika entri tidak ada.
func (l *Ledger) SetCreatedAt(entryID uuid.UUID, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.entries {
		if l.entries[i].ID == entryID {
			l.entries[i].CreatedAt = at
		}
	}
}
