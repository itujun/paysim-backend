package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// PaymentStatus adalah status payment request (invoice). Nilainya identik dengan CHECK
// constraint payment_requests.status (dijaga test di repository/postgres).
type PaymentStatus string

const (
	PaymentPending  PaymentStatus = "pending"
	PaymentPaid     PaymentStatus = "paid"
	PaymentExpired  PaymentStatus = "expired"
	PaymentRefunded PaymentStatus = "refunded" // refund selalu penuh (PRD US4.1)
)

func PaymentStatuses() []PaymentStatus {
	return []PaymentStatus{PaymentPending, PaymentPaid, PaymentExpired, PaymentRefunded}
}

// Masa berlaku invoice ditentukan merchant per invoice (PRD Bagian 9 poin 3).
const (
	DefaultPaymentTTL = 24 * time.Hour
	MinPaymentTTL     = 5 * time.Minute
	MaxPaymentTTL     = 7 * 24 * time.Hour

	// MaxPaymentDescriptionLen dihitung per rune; dicerminkan CHECK char_length di DB.
	MaxPaymentDescriptionLen = 255
)

var (
	ErrPaymentTTLOutOfRange       = errors.New("domain: masa berlaku payment request di luar batas")
	ErrPaymentDescriptionTooLong  = errors.New("domain: deskripsi payment request terlalu panjang")
	ErrPaymentAlreadyPaid         = errors.New("domain: payment request sudah dibayar")
	ErrPaymentExpired             = errors.New("domain: payment request kedaluwarsa")
	ErrPaymentNotRefundable       = errors.New("domain: payment request tidak bisa di-refund")
	errPaymentRequestMissingField = errors.New("domain: payment request tanpa merchant/callback")
)

// PaymentRequest adalah invoice merchant yang dibayar user dengan saldo wallet. Status adalah
// gerbang idempotensi alami checkout: hanya transisi pending → paid yang memindahkan uang,
// diputuskan di tx yang mengunci baris ini lebih dulu.
type PaymentRequest struct {
	ID           uuid.UUID
	MerchantID   uuid.UUID
	Amount       Money
	Description  *string // nil = tanpa deskripsi
	CallbackURL  string  // tujuan webhook invoice ini (default merchant atau override)
	Status       PaymentStatus
	PaidByUserID *uuid.UUID // terisi bersama PaidAt (chk_payment_requests_paid)
	ExpiresAt    time.Time  // berlaku [CreatedAt, ExpiresAt)
	PaidAt       *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// NewPaymentRequestParams: input yang SUDAH dinormalisasi usecase (deskripsi di-trim, callback
// sudah diselesaikan ke default merchant bila tidak di-override dan sudah divalidasi).
type NewPaymentRequestParams struct {
	MerchantID  uuid.UUID
	Amount      Money
	Description string        // "" = tanpa deskripsi
	CallbackURL string        // wajib terisi
	TTL         time.Duration // 0 = DefaultPaymentTTL
}

// NewPaymentRequest membuat invoice pending. CreatedAt diisi di sini (bukan default DB) karena
// ExpiresAt dihitung darinya dan dikembalikan ke merchant di response create.
func NewPaymentRequest(p NewPaymentRequestParams, now time.Time) (PaymentRequest, error) {
	ttl := p.TTL
	if ttl == 0 {
		ttl = DefaultPaymentTTL
	}
	switch {
	case p.MerchantID == uuid.Nil || p.CallbackURL == "":
		return PaymentRequest{}, errPaymentRequestMissingField
	case p.Amount <= 0:
		return PaymentRequest{}, ErrInvalidAmount
	case ttl < MinPaymentTTL || ttl > MaxPaymentTTL:
		return PaymentRequest{}, ErrPaymentTTLOutOfRange
	case utf8.RuneCountInString(p.Description) > MaxPaymentDescriptionLen:
		return PaymentRequest{}, ErrPaymentDescriptionTooLong
	}
	id, err := uuid.NewV7()
	if err != nil {
		return PaymentRequest{}, fmt.Errorf("domain: generate payment request id: %w", err)
	}
	now = dbTime(now)
	var desc *string
	if p.Description != "" {
		desc = new(p.Description)
	}
	return PaymentRequest{
		ID: id, MerchantID: p.MerchantID, Amount: p.Amount, Description: desc,
		CallbackURL: p.CallbackURL, Status: PaymentPending,
		ExpiresAt: dbTime(now.Add(ttl)), CreatedAt: now, UpdatedAt: now,
	}, nil
}

// IsExpired: status expired, atau masih pending tetapi batas waktunya sudah lewat — scanner
// auto-expire (T2.3) bisa terlambat, jadi checkout tidak boleh bergantung padanya.
func (p PaymentRequest) IsExpired(now time.Time) bool {
	return p.Status == PaymentExpired || (p.Status == PaymentPending && !now.Before(p.ExpiresAt))
}

// PaidBy: invoice sudah dibayar oleh userID — retry checkout user yang sama dijawab dengan
// hasil pembayaran yang sudah ada, bukan error (klien bisa kehilangan respons pertama).
func (p PaymentRequest) PaidBy(userID uuid.UUID) bool {
	return p.Status == PaymentPaid && p.PaidByUserID != nil && *p.PaidByUserID == userID
}

// MarkPaid: pending (belum lewat batas) → paid oleh userID. Panggil pada baris yang terkunci.
func (p *PaymentRequest) MarkPaid(userID uuid.UUID, now time.Time) error {
	switch {
	case userID == uuid.Nil:
		return errors.New("domain: pembayar payment request kosong")
	case p.Status == PaymentPaid || p.Status == PaymentRefunded:
		return ErrPaymentAlreadyPaid
	case p.IsExpired(now):
		return ErrPaymentExpired
	case p.Status != PaymentPending:
		return fmt.Errorf("domain: status payment request %q tidak valid", p.Status)
	}
	now = dbTime(now)
	p.Status, p.PaidByUserID, p.PaidAt, p.UpdatedAt = PaymentPaid, new(userID), &now, now
	return nil
}

// Expire: pending yang batas waktunya sudah lewat → expired (scanner T2.3). changed=false bila
// tidak ada yang perlu disimpan (masih berlaku, sudah dibayar, atau sudah expired).
func (p *PaymentRequest) Expire(now time.Time) (changed bool) {
	if p.Status != PaymentPending || now.Before(p.ExpiresAt) {
		return false
	}
	p.Status, p.UpdatedAt = PaymentExpired, dbTime(now)
	return true
}

// MarkRefunded: paid → refunded (refund penuh, sekali). PaidAt & PaidByUserID dipertahankan.
// Sudah refunded → ErrPaymentAlreadyRefunded (409); belum dibayar → ErrPaymentNotRefundable (422).
func (p *PaymentRequest) MarkRefunded(now time.Time) error {
	if p.Status == PaymentRefunded {
		return ErrPaymentAlreadyRefunded
	}
	if p.Status != PaymentPaid {
		return fmt.Errorf("%w: status %s", ErrPaymentNotRefundable, p.Status)
	}
	p.Status, p.UpdatedAt = PaymentRefunded, dbTime(now)
	return nil
}

// PaymentRequestRepository: operasi invoice di luar transaksi saldo. Checkout (T2.4) mengunci
// baris lewat Repos di dalam TxManager.WithinTx.
type PaymentRequestRepository interface {
	// Create menyimpan invoice baru (hasil NewPaymentRequest). ErrNotFound bila merchant tidak ada.
	Create(ctx context.Context, p PaymentRequest) error
	// GetByID membaca invoice (halaman checkout menampilkannya ke user mana pun yang memegang
	// tautannya, seperti invoice provider lain). ErrNotFound bila tidak ada.
	GetByID(ctx context.Context, id uuid.UUID) (PaymentRequest, error)
	// ExpireDue menandai paling banyak limit invoice pending yang batasnya sudah lewat (expires_at
	// <= now, aturan sama dengan PaymentRequest.Expire) menjadi expired, yang paling lama lewat
	// lebih dulu. Invoice yang sedang dikunci tx lain (checkout) DILEWATI, bukan ditunggu —
	// checkout memutuskan sendiri lewat IsExpired. Mengembalikan jumlah baris yang diubah.
	ExpireDue(ctx context.Context, now time.Time, limit int) (int, error)
	// ListForMerchant: invoice milik merchant, terbaru dulu (keyset created_at, id), beserta
	// ringkasan webhook terakhirnya. Mengambil paling banyak f.Limit baris.
	ListForMerchant(ctx context.Context, merchantID uuid.UUID, f MerchantPaymentFilter) ([]MerchantPayment, error)
}

// MerchantPaymentFilter: kriteria daftar invoice yang SUDAH divalidasi usecase.
type MerchantPaymentFilter struct {
	After *Cursor // nil = halaman pertama
	Limit int     // > 0
}

// MerchantPayment: invoice + status pengiriman webhook terakhirnya (dashboard merchant).
type MerchantPayment struct {
	PaymentRequest
	LastWebhook *WebhookSummary // nil = belum ada event (invoice belum dibayar)
}

// WebhookSummary: ringkasan event webhook terbaru sebuah invoice.
type WebhookSummary struct {
	EventType    WebhookEventType
	Status       WebhookStatus
	AttemptCount int
}

// PaymentRequestTxRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx: baris
// invoice dikunci PERTAMA (gerbang idempotensi alami checkout & refund), lalu wallet, lalu merchant.
type PaymentRequestTxRepository interface {
	// LockByID mengunci invoice (FOR NO KEY UPDATE). ErrNotFound bila tidak ada.
	LockByID(ctx context.Context, id uuid.UUID) (PaymentRequest, error)
	// UpdateStatus menyimpan Status, PaidByUserID, PaidAt, UpdatedAt hasil MarkPaid/MarkRefunded.
	UpdateStatus(ctx context.Context, p PaymentRequest) error
}
