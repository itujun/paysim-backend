package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// RefundStatus: hasil refund. Identik dengan CHECK refunds.status. Tanpa "pending": refund
// diproses sinkron dalam satu transaksi (uang hanya berpindah di ledger PaySim, tanpa pihak luar).
type RefundStatus string

const (
	RefundSucceeded RefundStatus = "succeeded"
	RefundFailed    RefundStatus = "failed"
)

func RefundStatuses() []RefundStatus { return []RefundStatus{RefundFailed, RefundSucceeded} }

func (s RefundStatus) Valid() bool { return slices.Contains(RefundStatuses(), s) }

// RefundFailureCode: alasan refund gagal saat dieksekusi (bukan prasyarat — prasyarat ditolak
// tanpa baris refund). Dikirim ke merchant di respons & webhook refund.failed.
type RefundFailureCode string

const (
	RefundInsufficientMerchantBalance RefundFailureCode = "insufficient_merchant_balance"
	RefundWalletBalanceLimit          RefundFailureCode = "wallet_balance_limit"
)

// MaxRefundReasonLen dihitung per rune; dicerminkan CHECK char_length di DB.
const MaxRefundReasonLen = 255

var (
	ErrRefundReasonTooLong = errors.New("domain: alasan refund terlalu panjang")
	// ErrPaymentAlreadyRefunded: invoice sudah di-refund (refund penuh, sekali) → 409.
	ErrPaymentAlreadyRefunded = errors.New("domain: payment request sudah di-refund")
)

// Refund adalah satu permintaan refund penuh atas invoice yang sudah dibayar (PRD US4.1).
type Refund struct {
	ID               uuid.UUID
	PaymentRequestID uuid.UUID
	MerchantID       uuid.UUID
	Amount           Money // selalu = amount invoice (refund penuh)
	Status           RefundStatus
	Reason           *string            // alasan dari merchant (opsional)
	FailureCode      *RefundFailureCode // terisi ⇔ failed
	// ReferenceID = UUIDv5 Idempotency-Key (UNIQUE): backstop bila state Redis hilang — retry
	// dengan key sama menemukan refund ini, bukan membuat refund baru.
	ReferenceID uuid.UUID
	ProcessedAt time.Time
}

// NewRefund membuat refund untuk invoice p (status ditentukan pemanggil setelah eksekusi:
// failure nil = succeeded). Prasyarat (invoice paid, milik merchant) dicek pemanggil di baris
// invoice yang terkunci.
func NewRefund(p PaymentRequest, reason string, ref uuid.UUID, failure *RefundFailureCode, now time.Time) (Refund, error) {
	if ref == uuid.Nil {
		return Refund{}, errors.New("domain: reference refund kosong")
	}
	if utf8.RuneCountInString(reason) > MaxRefundReasonLen {
		return Refund{}, ErrRefundReasonTooLong
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Refund{}, fmt.Errorf("domain: generate refund id: %w", err)
	}
	r := Refund{
		ID: id, PaymentRequestID: p.ID, MerchantID: p.MerchantID, Amount: p.Amount,
		Status: RefundSucceeded, ReferenceID: ref, ProcessedAt: dbTime(now),
	}
	if reason != "" {
		r.Reason = new(reason)
	}
	if failure != nil {
		r.Status, r.FailureCode = RefundFailed, new(*failure)
	}
	return r, nil
}

// RefundTxRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx: baris refund
// di-INSERT setelah invoice & merchant dikunci (kunci induk sebelum INSERT anak ber-FK).
type RefundTxRepository interface {
	Insert(ctx context.Context, r Refund) error
	// FindByReference: refund dengan reference_id ref (backstop Idempotency-Key). ErrNotFound bila tidak ada.
	FindByReference(ctx context.Context, ref uuid.UUID) (Refund, error)
}

// RefundFilter: kriteria daftar refund yang SUDAH divalidasi usecase. Urutan terbaru dulu,
// keyset (processed_at, id) — Cursor.CreatedAt berisi processed_at.
type RefundFilter struct {
	MerchantID *uuid.UUID // nil = semua merchant (admin)
	Status     *RefundStatus
	After      *Cursor
	Limit      int
}

// RefundListItem: refund + konteks tampilan (nama merchant, deskripsi invoice).
type RefundListItem struct {
	Refund
	MerchantName       string
	PaymentDescription *string
}

// RefundReader: riwayat refund (US5.4 merchant, panel admin) — baca saja, di luar tx.
type RefundReader interface {
	ListRefunds(ctx context.Context, f RefundFilter) ([]RefundListItem, error)
}
