package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

const (
	// Batas nominal per top-up (aturan bisnis PaySim, setara e-wallet Indonesia).
	MinTopupAmount domain.Money = 10_000_00
	MaxTopupAmount domain.Money = 10_000_000_00
	// TopupExpiry: masa berlaku sesi pembayaran gateway. Setelahnya Midtrans mengirim
	// notifikasi expire → status expired (T1.14), sehingga top-up pending tidak menggantung.
	TopupExpiry = 60 * time.Minute

	// markFailedTimeout: batas waktu menandai top-up failed setelah gateway gagal. Memakai ctx
	// terpisah dari request agar tetap tercatat walau client sudah pergi.
	markFailedTimeout = 5 * time.Second
)

type TopupInput struct {
	UserID uuid.UUID // dari access token, bukan body request (anti-IDOR)
	Amount domain.Money
}

type TopupResult struct {
	Topup     domain.Topup
	ExpiresAt time.Time // batas bayar di halaman gateway
}

// CreateTopup membuat top-up pending lalu sesi pembayaran Midtrans Snap. Saldo TIDAK berubah
// di sini — wallet hanya di-credit setelah webhook Midtrans terverifikasi (T1.14–T1.15).
//
// Urutan: baris topups (pending) disimpan DULU, baru gateway dipanggil — notifikasi webhook
// selalu menemukan order_id-nya. Panggilan gateway di luar transaksi DB (tidak ada lock yang
// tertahan selama I/O eksternal). Gateway gagal → top-up ditandai failed, error dibungkus
// domain.ErrGatewayUnavailable (502). Client cukup membuat top-up baru (tanpa saldo berpindah,
// jadi tidak butuh Idempotency-Key).
func (s *Service) CreateTopup(ctx context.Context, in TopupInput) (TopupResult, error) {
	if err := validateTopupAmount(in.Amount); err != nil {
		return TopupResult{}, err
	}
	w, err := s.GetBalance(ctx, in.UserID)
	if err != nil {
		return TopupResult{}, err
	}
	if !w.OwnerActive { // Auth stateless: token sah ≤ 15 menit setelah akun dinonaktifkan
		return TopupResult{}, domain.ErrAccountInactive
	}

	t, err := domain.NewTopup(w.ID, in.Amount, s.now())
	if err != nil {
		return TopupResult{}, err
	}
	if err := s.topups.Create(ctx, t); err != nil {
		return TopupResult{}, err
	}

	p, err := s.gateway.CreatePayment(ctx, domain.GatewayPaymentRequest{
		OrderID: t.OrderID, Amount: t.Amount, StartTime: t.CreatedAt, Expiry: TopupExpiry,
	})
	if err != nil {
		markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markFailedTimeout)
		defer cancel()
		if markErr := s.topups.MarkFailed(markCtx, t.ID); markErr != nil {
			err = errors.Join(err, fmt.Errorf("wallet: tandai topup %s failed: %w", t.ID, markErr))
		}
		return TopupResult{}, err
	}
	// Gagal di sini (DB putus) → baris tetap pending tanpa sesi; client tidak menerima link
	// pembayaran sehingga tidak ada pembayaran yang bisa masuk, dan cukup mengulang top-up.
	if err := s.topups.AttachPayment(ctx, t.ID, p); err != nil {
		return TopupResult{}, err
	}
	t.SnapToken, t.RedirectURL = new(p.Token), new(p.RedirectURL)
	return TopupResult{Topup: t, ExpiresAt: t.CreatedAt.Add(TopupExpiry)}, nil
}

func validateTopupAmount(amount domain.Money) error {
	switch {
	case amount <= 0:
		return domain.Invalid("amount", "harus lebih dari 0")
	case amount%100 != 0:
		return domain.Invalid("amount", "harus rupiah utuh (tanpa sen)")
	case amount < MinTopupAmount || amount > MaxTopupAmount:
		return domain.Invalid("amount", "minimal %s dan maksimal %s", MinTopupAmount, MaxTopupAmount)
	}
	return nil
}

// GetTopup membaca status top-up milik pemilik access token — dipakai halaman hasil top-up
// (polling sampai status bukan pending). Top-up orang lain = tidak ada (ErrTopupNotFound).
func (s *Service) GetTopup(ctx context.Context, userID, topupID uuid.UUID) (TopupResult, error) {
	t, err := s.topups.GetForUser(ctx, topupID, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return TopupResult{}, fmt.Errorf("%w: id=%s", ErrTopupNotFound, topupID)
	}
	if err != nil {
		return TopupResult{}, err
	}
	return TopupResult{Topup: t, ExpiresAt: t.CreatedAt.Add(TopupExpiry)}, nil
}

// SimulateTopupInput: TopupInput + reference deterministik dari Idempotency-Key.
type SimulateTopupInput struct {
	UserID      uuid.UUID
	Amount      domain.Money
	ReferenceID uuid.UUID // wajib; menentukan order_id (SIM-<hex>) → backstop retry
}

// SimulateTopup menambah saldo TANPA pembayaran (jalur cadangan demo US2.2; route hanya ada bila
// ENABLE_SIMULATED_TOPUP=true). Memakai jalur yang sama dengan webhook Midtrans: baris topups
// (source simulated) → Topup.Apply(success) → creditTopup → UpdateStatus, semuanya satu tx —
// riwayat & GET /topups/:id otomatis berlaku. Aturan nominal identik dengan CreateTopup.
//
// Backstop Idempotency-Key: order_id = SIM-<reference>. Top-up dengan order_id itu sudah ada →
// dikembalikan tanpa credit baru; nominal berbeda → domain.ErrIdempotencyKeyReused.
func (s *Service) SimulateTopup(ctx context.Context, in SimulateTopupInput) (TopupResult, error) {
	if err := validateTopupAmount(in.Amount); err != nil {
		return TopupResult{}, err
	}
	if in.ReferenceID == uuid.Nil {
		return TopupResult{}, errMissingReference
	}
	w, err := s.GetBalance(ctx, in.UserID)
	if err != nil {
		return TopupResult{}, err
	}
	if !w.OwnerActive { // aksi user langsung, beda dengan webhook yang tetap meng-credit
		return TopupResult{}, domain.ErrAccountInactive
	}

	t, err := domain.NewSimulatedTopup(w.ID, in.Amount, s.now(), in.ReferenceID)
	if err != nil {
		return TopupResult{}, err
	}
	err = s.tx.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		// Wallet dikunci SEBELUM baris topups disisipkan (kunci induk sebelum INSERT anak ber-FK).
		// INSERT topups mengambil FOR KEY SHARE pada baris wallet; dengan lock wallet FOR UPDATE,
		// urutan sebaliknya deadlock (T1.16: 20 simulasi serentak → 1 sukses). Lapisan pertama
		// kini LockWalletsByIDs = FOR NO KEY UPDATE (tidak bentrok dengan KEY SHARE); urutan ini
		// lapisan kedua dan dijaga guard memory errFKLockUpgrade. Aman terhadap webhook
		// (topups → wallets): simulasi tidak pernah menunggu lock baris topups yang sudah ada.
		if _, err := r.Wallets.LockByIDs(ctx, t.WalletID); err != nil {
			return err
		}
		// Backstop: dicek setelah lock wallet — retry serentak dengan reference sama antre di
		// lock dan membaca baris yang di-COMMIT yang pertama.
		prior, err := r.Topups.LockByOrderID(ctx, t.OrderID)
		switch {
		case err == nil:
			if prior.WalletID != t.WalletID || prior.Amount != t.Amount || prior.Source != domain.TopupSourceSimulated {
				return domain.ErrIdempotencyKeyReused
			}
			t = prior
			return nil
		case !errors.Is(err, domain.ErrNotFound):
			return err
		}
		if err := r.Topups.Create(ctx, t); err != nil {
			return err
		}
		changed, err := t.Apply(domain.TopupSuccess, s.now())
		if err != nil {
			return err
		}
		if !changed {
			return fmt.Errorf("wallet: top-up simulasi %s tidak berpindah ke success", t.ID)
		}
		if err := creditTopup(ctx, r, t); err != nil {
			return err
		}
		return r.Topups.UpdateStatus(ctx, t)
	})
	if err != nil {
		return TopupResult{}, err
	}
	return TopupResult{Topup: t, ExpiresAt: t.CreatedAt.Add(TopupExpiry)}, nil
}
