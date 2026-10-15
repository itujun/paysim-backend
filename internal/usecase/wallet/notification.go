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
	// errCreditNotImplemented: credit wallet dikerjakan di T1.15. Sampai saat itu notifikasi
	// sukses ditolak (500) agar Midtrans mengulang, bukan dianggap selesai lalu hilang.
	errCreditNotImplemented = errors.New("wallet: credit top-up belum diimplementasikan (T1.15)")
)

// HandleTopupNotification memproses notifikasi HTTP dari payment gateway.
//
//  1. Signature diverifikasi gateway SEBELUM menyentuh DB (payload palsu ditolak murah).
//  2. Baris top-up dikunci (FOR UPDATE) lalu status diputuskan domain.Topup.Apply di tx yang
//     sama — notifikasi ganda untuk satu order diproses berurutan, yang kedua jadi no-op.
//  3. Nominal notifikasi wajib sama dengan nominal tersimpan; selisih tidak pernah diterapkan.
//
// nil = selesai (termasuk duplikat/terlambat) → handler membalas 2xx agar gateway berhenti
// mengulang. ErrTopupAmountMismatch, domain.ErrTopupStatusConflict, ErrNotificationIgnored juga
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
		if t.Status == domain.TopupSuccess {
			return errCreditNotImplemented // TODO(T1.15): credit wallet + ledger topup di tx ini
		}
		return r.Topups.UpdateStatus(ctx, t)
	})
}
