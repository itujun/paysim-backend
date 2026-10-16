package domain

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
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

// TopupSource adalah asal top-up. Nilainya identik dengan CHECK constraint topups.source
// (dijaga test di repository/postgres).
type TopupSource string

const (
	TopupSourceMidtrans  TopupSource = "midtrans"  // Snap + webhook terverifikasi
	TopupSourceSimulated TopupSource = "simulated" // top-up simulasi instan (jalur cadangan demo)
)

func TopupSources() []TopupSource { return []TopupSource{TopupSourceMidtrans, TopupSourceSimulated} }

// LedgerType: jenis entri ledger saat top-up dari sumber ini di-credit. "" untuk sumber tak dikenal.
func (s TopupSource) LedgerType() TransactionType {
	switch s {
	case TopupSourceMidtrans:
		return TransactionTopup
	case TopupSourceSimulated:
		return TransactionTopupSimulated
	}
	return ""
}

// ErrTopupNotWhole: gateway (Midtrans IDR) hanya menerima rupiah utuh; dicerminkan CHECK
// amount = trunc(amount) di DB.
var ErrTopupNotWhole = errors.New("domain: nominal top-up harus rupiah utuh")

// Topup adalah satu permintaan top-up wallet lewat payment gateway. Wallet hanya di-credit
// pada transisi pending → success (T1.15); baris ini sekaligus gerbang idempotensi webhook.
type Topup struct {
	ID       uuid.UUID
	WalletID uuid.UUID
	// OrderID dikirim ke gateway & menjadi kunci lookup notifikasi. Midtrans: sama dengan ID
	// (string UUIDv7, 36 karakter ≤ batas 50) — tidak perlu generator kedua. Simulasi: "SIM-<hex>".
	OrderID     string
	Amount      Money
	Status      TopupStatus
	Source      TopupSource
	SnapToken   *string // nil sampai sesi pembayaran gateway berhasil dibuat
	RedirectURL *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	SettledAt   *time.Time // terisi tepat saat pending → success
}

// NewTopup membuat top-up Midtrans pending. CreatedAt diisi di sini (bukan default DB)
// karena juga menjadi start_time masa berlaku sesi pembayaran di gateway.
func NewTopup(walletID uuid.UUID, amount Money, now time.Time) (Topup, error) {
	return newTopup(walletID, amount, now, TopupSourceMidtrans, uuid.UUID.String)
}

// NewSimulatedTopup membuat top-up simulasi pending (langsung di-Apply success oleh usecase).
// OrderID "SIM-" + 32 hex reference (36 karakter): reference = UUIDv5 Idempotency-Key, sehingga
// retry dengan key sama menghasilkan order_id sama — UNIQUE topups.order_id menjadi backstop bila
// state Redis hilang. Tidak pernah bentrok dengan order_id Midtrans (UUID berstrip). ID tetap UUIDv7.
func NewSimulatedTopup(walletID uuid.UUID, amount Money, now time.Time, ref uuid.UUID) (Topup, error) {
	if ref == uuid.Nil {
		return Topup{}, errors.New("domain: reference top-up simulasi kosong")
	}
	return newTopup(walletID, amount, now, TopupSourceSimulated, func(uuid.UUID) string {
		return SimulatedOrderID(ref)
	})
}

// SimulatedOrderID: order_id top-up simulasi untuk reference ref.
func SimulatedOrderID(ref uuid.UUID) string { return "SIM-" + hex.EncodeToString(ref[:]) }

// dbTime: presisi TIMESTAMPTZ (mikrodetik). Waktu entitas dibulatkan di sini agar nilai yang
// dikembalikan ke klien sama persis dengan yang tersimpan — response pertama dan pembacaan
// ulang dari DB (GET /topups/:id, replay backstop Idempotency-Key) identik byte demi byte.
func dbTime(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

func newTopup(walletID uuid.UUID, amount Money, now time.Time, src TopupSource, orderID func(uuid.UUID) string) (Topup, error) {
	now = dbTime(now)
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
		ID: id, WalletID: walletID, OrderID: orderID(id), Amount: amount,
		Status: TopupPending, Source: src, CreatedAt: now, UpdatedAt: now,
	}, nil
}

var (
	// ErrTopupStatusConflict: gateway melaporkan status final yang bertentangan dengan status
	// final kita, dan salah satunya success (mis. settlement untuk top-up yang sudah failed
	// karena timeout Snap). Uang & saldo tidak sinkron → wajib direkonsiliasi manual.
	ErrTopupStatusConflict = errors.New("domain: status top-up dari gateway bertentangan dengan status tersimpan")
	// ErrTopupAmountMismatch: nominal notifikasi gateway ≠ nominal top-up tersimpan.
	ErrTopupAmountMismatch = errors.New("domain: nominal notifikasi tidak sama dengan nominal top-up")
)

// Apply menerapkan status final dari gateway. changed=false berarti tidak ada yang perlu
// disimpan: notifikasi pending, duplikat (status sama), atau terlambat setelah status final
// lain yang tidak melibatkan uang (mis. expire setelah failed). Hanya transisi dari pending
// yang mengubah top-up; success mengisi SettledAt (pasangan CHECK chk_topups_settled_at).
func (t *Topup) Apply(to TopupStatus, now time.Time) (changed bool, err error) {
	switch {
	case to == TopupPending || to == t.Status:
		return false, nil
	case !slices.Contains(TopupStatuses(), to):
		return false, fmt.Errorf("domain: status top-up %q tidak valid", to)
	case t.Status != TopupPending:
		if t.Status == TopupSuccess || to == TopupSuccess {
			return false, fmt.Errorf("%w: tersimpan %s, gateway %s", ErrTopupStatusConflict, t.Status, to)
		}
		return false, nil
	}
	now = dbTime(now)
	t.Status, t.UpdatedAt = to, now
	if to == TopupSuccess {
		t.SettledAt = &now
	}
	return true, nil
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
	// GetForUser membaca top-up milik userID. ErrNotFound jika ID tidak ada ATAU milik user
	// lain — kepemilikan difilter di query, tidak dibedakan (anti-IDOR).
	GetForUser(ctx context.Context, id, userID uuid.UUID) (Topup, error)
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

// TopupTxRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx:
// baris top-up dikunci selama status diputuskan, sehingga dua notifikasi bersamaan untuk
// order yang sama diproses berurutan (gerbang idempotensi credit).
type TopupTxRepository interface {
	// Create menyimpan top-up baru di dalam tx (top-up simulasi: insert → success → credit
	// dalam satu commit). Baris baru otomatis terkunci sampai tx selesai.
	Create(ctx context.Context, t Topup) error
	// LockByOrderID mengunci top-up (SELECT ... FOR NO KEY UPDATE). ErrNotFound jika tidak ada.
	LockByOrderID(ctx context.Context, orderID string) (Topup, error)
	// UpdateStatus menyimpan Status, SettledAt, dan UpdatedAt hasil Apply.
	UpdateStatus(ctx context.Context, t Topup) error
}

var (
	// ErrInvalidSignature: signature notifikasi tidak cocok — bukan dari gateway (atau dirusak).
	ErrInvalidSignature = errors.New("domain: signature notifikasi tidak valid")
	// ErrInvalidNotification: payload notifikasi tidak bisa dibaca / field wajib kosong.
	ErrInvalidNotification = errors.New("domain: payload notifikasi tidak valid")
)

// TopupNotification adalah notifikasi gateway yang sudah terverifikasi signature-nya.
type TopupNotification struct {
	OrderID string
	Amount  Money
	// Status hasil pemetaan status gateway; "" = status yang tidak relevan untuk top-up
	// (mis. refund/chargeback) — diabaikan tetapi dicatat.
	Status        TopupStatus
	GatewayStatus string // status mentah gateway, untuk log/rekonsiliasi
}

// TopupGateway adalah payment gateway eksternal. Implementasi wajib membatasi waktu panggilan
// dan membungkus kegagalan gateway dengan ErrGatewayUnavailable; error dari ctx pemanggil
// (Canceled/DeadlineExceeded) diteruskan apa adanya.
//
// ParseNotification memverifikasi signature body notifikasi SEBELUM membaca isinya lebih jauh:
// ErrInvalidSignature / ErrInvalidNotification bila gagal.
type TopupGateway interface {
	CreatePayment(ctx context.Context, req GatewayPaymentRequest) (GatewayPayment, error)
	ParseNotification(body []byte) (TopupNotification, error)
}
