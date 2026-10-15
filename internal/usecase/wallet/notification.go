package wallet

import (
	"context"
	"errors"
	"fmt"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	// ErrTopupNotFound: order_id notifikasi tidak dikenal (bukan top-up PaySim).
	ErrTopupNotFound = errors.New("wallet: top-up tidak ditemukan")
	// ErrNotificationIgnored: status gateway tidak relevan untuk top-up (refund, chargeback,
	// dll.). Tidak ada yang diubah, tetapi perlu dicatat karena bisa berarti uang berpindah.
	ErrNotificationIgnored = errors.New("wallet: status notifikasi gateway diabaikan")
)

// HandleTopupNotification memproses notifikasi HTTP dari payment gateway.
//
//  1. Signature diverifikasi gateway SEBELUM menyentuh DB (payload palsu ditolak murah).
//  2. Baris top-up dikunci (FOR UPDATE) lalu status diputuskan domain.Topup.Apply di tx yang
//     sama — notifikasi ganda untuk satu order diproses berurutan, yang kedua jadi no-op.
//  3. Nominal notifikasi wajib sama dengan nominal tersimpan; selisih tidak pernah diterapkan.
//  4. Transisi ke success meng-credit wallet di tx yang SAMA: lock wallet → Credit →
//     UpdateBalance → entri ledger topup (reference_id = topups.id) → UpdateStatus. Urutan lock
//     selalu topups → wallet (tidak ada jalur yang mengunci sebaliknya), jadi tidak bisa deadlock.
//     Status success & credit selalu commit bersama, atau rollback bersama.
//
// nil = selesai (termasuk duplikat/terlambat) → handler membalas 2xx agar gateway berhenti
// mengulang. ErrTopupAmountMismatch, domain.ErrTopupStatusConflict, ErrNotificationIgnored, dan
// domain.ErrMoneyOverflow (credit melewati MaxMoney; tx rollback, top-up tetap pending) juga
// dibalas 2xx (mengulang tidak mengubah hasil) tetapi wajib dicatat ERROR untuk rekonsiliasi.
func (s *Service) HandleTopupNotification(ctx context.Context, body []byte) error {
	n, err := s.gateway.ParseNotification(body)
	if err != nil {
		return err
	}
	if n.Status == "" {
		return fmt.Errorf("%w: order_id=%s status=%s", ErrNotificationIgnored, n.OrderID, n.GatewayStatus)
	}

	return s.tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		t, err := r.Topups.LockByOrderID(ctx, n.OrderID)
		if errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("%w: order_id=%s", ErrTopupNotFound, n.OrderID)
		}
		if err != nil {
			return err
		}
		if n.Amount != t.Amount {
			return fmt.Errorf("%w: order_id=%s tersimpan=%s notifikasi=%s status=%s",
				domain.ErrTopupAmountMismatch, n.OrderID, t.Amount, n.Amount, n.GatewayStatus)
		}

		changed, err := t.Apply(n.Status, s.now())
		if err != nil {
			return fmt.Errorf("order_id=%s: %w", n.OrderID, err)
		}
		if !changed {
			return nil
		}
		// Topup.Apply satu-satunya penentu transisi; di sini hanya bereaksi pada hasilnya.
		if t.Status == domain.TopupSuccess {
			if err := creditTopup(ctx, r, t); err != nil {
				return fmt.Errorf("order_id=%s: credit wallet: %w", n.OrderID, err)
			}
		}
		return r.Topups.UpdateStatus(ctx, t)
	})
}

// creditTopup menambah saldo wallet pemilik top-up + entri ledger topup. Dipanggil di dalam tx
// yang sudah mengunci baris topups. Pemilik nonaktif tetap di-credit: uangnya sudah dibayar di
// gateway, menolak credit sama dengan menghilangkan uang user.
func creditTopup(ctx context.Context, r domain.Repos, t domain.Topup) error {
	ws, err := r.Wallets.LockByIDs(ctx, t.WalletID)
	if err != nil {
		return err // ErrWalletNotFound mustahil (FK topups.wallet_id) → 500
	}
	w := &ws[0]
	if err := w.Credit(t.Amount); err != nil {
		return err
	}
	if err := r.Wallets.UpdateBalance(ctx, w.ID, w.Balance); err != nil {
		return err
	}
	entry, err := domain.NewWalletEntry(*w, domain.TransactionTopup, t.Amount, domain.EntryRef{ReferenceID: new(t.ID)})
	if err != nil {
		return err
	}
	return r.Transactions.Insert(ctx, entry)
}
