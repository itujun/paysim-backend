package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewRefund(t *testing.T) {
	p := newPending(t)
	ref := uuid.Must(uuid.NewV7())
	now := time.Date(2026, 10, 20, 10, 0, 0, 999, time.UTC)

	r, err := NewRefund(p, "Barang rusak", ref, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != RefundSucceeded || r.FailureCode != nil || r.Amount != p.Amount || r.PaymentRequestID != p.ID ||
		r.MerchantID != p.MerchantID || r.ReferenceID != ref || *r.Reason != "Barang rusak" ||
		!r.ProcessedAt.Equal(now.Truncate(time.Microsecond)) || r.ID.Version() != 7 {
		t.Errorf("refund = %+v", r)
	}

	code := RefundInsufficientMerchantBalance
	failed, err := NewRefund(p, "", ref, &code, now)
	if err != nil || failed.Status != RefundFailed || *failed.FailureCode != code || failed.Reason != nil {
		t.Errorf("refund gagal = %+v err %v", failed, err)
	}
	code = RefundWalletBalanceLimit // pointer hasil disalin, bukan dibagi
	if *failed.FailureCode != RefundInsufficientMerchantBalance {
		t.Error("FailureCode berbagi pointer dengan pemanggil")
	}

	if _, err := NewRefund(p, strings.Repeat("é", MaxRefundReasonLen), ref, nil, now); err != nil {
		t.Errorf("alasan 255 rune ditolak: %v", err)
	}
	if _, err := NewRefund(p, strings.Repeat("a", MaxRefundReasonLen+1), ref, nil, now); !errors.Is(err, ErrRefundReasonTooLong) {
		t.Errorf("alasan 256: %v", err)
	}
	if _, err := NewRefund(p, "", uuid.Nil, nil, now); err == nil {
		t.Error("reference kosong diterima")
	}
}
