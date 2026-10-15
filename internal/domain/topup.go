package domain

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// TopupStatus adalah status top-up Midtrans. Nilainya identik dengan CHECK constraint
// topups.status (dijaga test di repository/postgres).
type TopupStatus string

const (
	TopupPending TopupStatus = "pending"
	TopupSuccess TopupStatus = "success" // wallet sudah di-credit
	TopupFailed  TopupStatus = "failed"  // deny / cancel / failure dari Midtrans, atau Snap gagal dibuat
	TopupExpired TopupStatus = "expired"
)

func TopupStatuses() []TopupStatus {
	return []TopupStatus{TopupPending, TopupSuccess, TopupFailed, TopupExpired}
}

// ErrTopupNotWhole: gateway (Midtrans IDR) hanya menerima rupiah utuh; dicerminkan CHECK
// amount = trunc(amount) di DB.
var ErrTopupNotWhole = errors.New("domain: nominal top-up harus rupiah utuh")

// Topup adalah satu permintaan top-up wallet lewat payment gateway. Wallet hanya di-credit
// pada transisi pending → success (T1.15); baris ini sekaligus gerbang idempotensi webhook.
type Topup struct {
	ID       uuid.UUID
	WalletID uuid.UUID
	// OrderID dikirim ke gateway & menjadi kunci lookup notifikasi. Sama dengan ID (string
	// UUIDv7, 36 karakter ≤ batas 50 Midtrans) — tidak perlu generator kedua.
	OrderID     string
	Amount      Money
	Status      TopupStatus
	SnapToken   *string // nil sampai sesi pembayaran gateway berhasil dibuat
	RedirectURL *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	SettledAt   *time.Time // terisi tepat saat pending → success
}

// NewTopup membuat top-up pending untuk wallet. CreatedAt diisi di sini (bukan default DB)
// karena juga menjadi start_time masa berlaku sesi pembayaran di gateway.
func NewTopup(walletID uuid.UUID, amount Money, now time.Time) (Topup, error) {
	switch {
	case amount <= 0:
		return Topup{}, ErrInvalidAmount
	case amount%100 != 0:
		return Topup{}, ErrTopupNotWhole
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Topup{}, fmt.Errorf("domain: generate topup id: %w", err)
	}
	return Topup{
		ID: id, WalletID: walletID, OrderID: id.String(), Amount: amount,
		Status: TopupPending, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// TopupRepository: operasi top-up di luar transaksi saldo. Setiap method satu statement
// atomik; transisi status bersyarat (WHERE status = 'pending') sehingga aman terhadap
// notifikasi webhook yang datang bersamaan. Credit wallet (T1.15) lewat TxManager.
type TopupRepository interface {
	Create(ctx context.Context, t Topup) error
	// AttachPayment menyimpan sesi pembayaran gateway pada top-up yang masih pending.
	// ErrNotFound jika ID tidak ada atau status sudah bukan pending.
	AttachPayment(ctx context.Context, id uuid.UUID, p GatewayPayment) error
	// MarkFailed: pending → failed. ErrNotFound jika ID tidak ada atau status sudah bukan pending.
	MarkFailed(ctx context.Context, id uuid.UUID) error
}

// ErrGatewayUnavailable: payment gateway gagal (timeout, 5xx, request/key ditolak). Bukan
// kesalahan input client — handler memetakannya ke 502.
var ErrGatewayUnavailable = errors.New("domain: payment gateway gagal")

// GatewayPaymentRequest adalah permintaan sesi pembayaran ke gateway.
type GatewayPaymentRequest struct {
	OrderID string
	Amount  Money // rupiah utuh
	// Sesi berlaku [StartTime, StartTime+Expiry). Setelahnya gateway mengirim notifikasi expire.
	StartTime time.Time
	Expiry    time.Duration
}

// GatewayPayment adalah sesi pembayaran yang dibuat gateway (Midtrans Snap).
type GatewayPayment struct {
	Token       string // untuk popup snap.js
	RedirectURL string // halaman pembayaran hosted gateway
}

// TopupGateway adalah payment gateway eksternal. Implementasi wajib membatasi waktu panggilan
// dan membungkus kegagalan gateway dengan ErrGatewayUnavailable; error dari ctx pemanggil
// (Canceled/DeadlineExceeded) diteruskan apa adanya.
type TopupGateway interface {
	CreatePayment(ctx context.Context, req GatewayPaymentRequest) (GatewayPayment, error)
}
