package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	errTopupOrderIDUnique = errors.New("memory: melanggar UNIQUE topups.order_id")
	errTopupCheck         = errors.New("memory: melanggar CHECK topups")
	errTopupWalletFK      = errors.New("memory: melanggar FK topups.wallet_id")
	errFKLockUpgrade      = errors.New("memory: insert topups sebelum wallet dikunci (konvensi kunci induk dulu; FK KEY SHARE → FOR UPDATE = deadlock)")
)

// TopupRepository menyimpan top-up di Ledger yang sama dengan wallet (FK wallet_id ikut
// diperiksa). Meniru constraint migrasi 000007 dan transisi bersyarat status = 'pending'.
type TopupRepository struct {
	l *Ledger
}

var _ domain.TopupRepository = TopupRepository{}

func (l *Ledger) Topups() TopupRepository { return TopupRepository{l: l} }

func (r TopupRepository) Create(ctx context.Context, t domain.Topup) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	return r.l.insertTopup(t)
}

// insertTopup meniru constraint migrasi 000007/000008. Pemanggil memegang mu.
func (l *Ledger) insertTopup(t domain.Topup) error {
	switch {
	case t.Amount <= 0 || t.Amount%100 != 0, len(t.OrderID) == 0, len(t.OrderID) > 50,
		!slices.Contains(domain.TopupStatuses(), t.Status), !slices.Contains(domain.TopupSources(), t.Source),
		(t.Status == domain.TopupSuccess) != (t.SettledAt != nil):
		return fmt.Errorf("%w: %+v", errTopupCheck, t)
	}
	if _, ok := l.wallets[t.WalletID]; !ok {
		return errTopupWalletFK
	}
	for _, x := range l.topups {
		if x.OrderID == t.OrderID {
			return errTopupOrderIDUnique
		}
	}
	l.topups[t.ID] = t
	return nil
}

func (r TopupRepository) AttachPayment(ctx context.Context, id uuid.UUID, p domain.GatewayPayment) error {
	return r.updatePending(ctx, id, func(t *domain.Topup) {
		t.SnapToken, t.RedirectURL = new(p.Token), new(p.RedirectURL)
	})
}

func (r TopupRepository) MarkFailed(ctx context.Context, id uuid.UUID) error {
	return r.updatePending(ctx, id, func(t *domain.Topup) { t.Status = domain.TopupFailed })
}

func (r TopupRepository) GetForUser(ctx context.Context, id, userID uuid.UUID) (domain.Topup, error) {
	if err := ctx.Err(); err != nil {
		return domain.Topup{}, err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	t, ok := r.l.topups[id]
	if !ok || r.l.wallets[t.WalletID].UserID != userID {
		return domain.Topup{}, fmt.Errorf("memory: topup %s: %w", id, domain.ErrNotFound)
	}
	return t, nil
}

// updatePending setara UPDATE ... WHERE id = $1 AND status = 'pending' (0 baris → ErrNotFound).
func (r TopupRepository) updatePending(ctx context.Context, id uuid.UUID, fn func(*domain.Topup)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	t, ok := r.l.topups[id]
	if !ok || t.Status != domain.TopupPending {
		return fmt.Errorf("memory: topup %s: %w", id, domain.ErrNotFound)
	}
	fn(&t)
	t.UpdatedAt = time.Now()
	r.l.topups[id] = t
	return nil
}

// Get (helper test, setara SELECT manual) mengembalikan top-up by ID.
func (r TopupRepository) Get(id uuid.UUID) (domain.Topup, bool) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	t, ok := r.l.topups[id]
	return t, ok
}

// All (helper test) mengembalikan semua top-up, urut pembuatan (ID UUIDv7 monoton).
func (r TopupRepository) All() []domain.Topup {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	out := make([]domain.Topup, 0, len(r.l.topups))
	for _, t := range r.l.topups {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b domain.Topup) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out
}

// Create (dalam tx): mu sudah dipegang WithinTx; rollback membuang baris lewat snapshot.
//
// Wallet pemilik WAJIB sudah dikunci tx ini (errFKLockUpgrade): konvensi "kunci induk sebelum
// INSERT anak ber-FK". Di Postgres, INSERT memeriksa FK dengan FOR KEY SHARE pada baris wallet;
// bila wallet dikunci FOR UPDATE sesudahnya, dua tx serentak deadlock. LockWalletsByIDs kini
// FOR NO KEY UPDATE (tidak bentrok), jadi guard ini lapisan kedua — tetap dijaga agar jalur yang
// suatu saat memakai FOR UPDATE tidak diam-diam kembali ke pola deadlock. Mutex global tidak bisa
// deadlock, jadi pola itu hanya ketahuan lewat guard ini.
func (s *txScope) Create(_ context.Context, t domain.Topup) error {
	if err := s.enter(); err != nil {
		return err
	}
	if !s.locked[t.WalletID] {
		return fmt.Errorf("%w: wallet %s", errFKLockUpgrade, t.WalletID)
	}
	return s.l.insertTopup(t)
}

// LockByOrderID: mutex global WithinTx sudah setara row lock untuk seluruh data.
func (s *txScope) LockByOrderID(_ context.Context, orderID string) (domain.Topup, error) {
	if err := s.enter(); err != nil {
		return domain.Topup{}, err
	}
	for _, t := range s.l.topups {
		if t.OrderID == orderID {
			return t, nil
		}
	}
	return domain.Topup{}, fmt.Errorf("memory: topup %q: %w", orderID, domain.ErrNotFound)
}

// UpdateStatus meniru CHECK status & chk_topups_settled_at.
func (s *txScope) UpdateStatus(_ context.Context, t domain.Topup) error {
	if err := s.enter(); err != nil {
		return err
	}
	cur, ok := s.l.topups[t.ID]
	if !ok {
		return fmt.Errorf("memory: topup %s: %w", t.ID, domain.ErrNotFound)
	}
	if !slices.Contains(domain.TopupStatuses(), t.Status) || (t.Status == domain.TopupSuccess) != (t.SettledAt != nil) {
		return fmt.Errorf("%w: status=%s settled_at=%v", errTopupCheck, t.Status, t.SettledAt)
	}
	cur.Status, cur.SettledAt, cur.UpdatedAt = t.Status, t.SettledAt, t.UpdatedAt
	s.l.topups[t.ID] = cur
	return nil
}
