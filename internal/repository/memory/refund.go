package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	errRefundCheck  = errors.New("memory: melanggar CHECK refunds")
	errRefundFK     = errors.New("memory: melanggar FK refunds")
	errRefundUnique = errors.New("memory: melanggar UNIQUE refunds (reference_id / satu sukses per invoice)")
)

// refundScope: tabel refunds milik satu WithinTx. Meniru constraint 000012 + guard "invoice &
// merchant dikunci tx ini" (kunci induk sebelum INSERT anak ber-FK).
type refundScope struct{ s *txScope }

var _ domain.RefundTxRepository = refundScope{}

func (r refundScope) Insert(_ context.Context, f domain.Refund) error {
	s := r.s
	if err := s.enter(); err != nil {
		return err
	}
	switch {
	case f.Amount <= 0, !slices.Contains(domain.RefundStatuses(), f.Status), f.ReferenceID == uuid.Nil,
		(f.Status == domain.RefundFailed) != (f.FailureCode != nil),
		f.Reason != nil && (*f.Reason == "" || utf8.RuneCountInString(*f.Reason) > domain.MaxRefundReasonLen):
		return fmt.Errorf("%w: %+v", errRefundCheck, f)
	}
	if _, ok := s.l.payments[f.PaymentRequestID]; !ok {
		return errRefundFK
	}
	if _, ok := s.l.merchants[f.MerchantID]; !ok {
		return errRefundFK
	}
	if !s.lockedPayments[f.PaymentRequestID] || !s.lockedMerchants[f.MerchantID] {
		return fmt.Errorf("%w: refund %s", errParentNotLocked, f.ID)
	}
	for _, x := range s.l.refunds {
		if x.ReferenceID == f.ReferenceID || x.ID == f.ID ||
			(f.Status == domain.RefundSucceeded && x.Status == domain.RefundSucceeded && x.PaymentRequestID == f.PaymentRequestID) {
			return errRefundUnique
		}
	}
	s.l.refunds[f.ID] = f
	return nil
}

func (r refundScope) FindByReference(_ context.Context, ref uuid.UUID) (domain.Refund, error) {
	if err := r.s.enter(); err != nil {
		return domain.Refund{}, err
	}
	for _, x := range r.s.l.refunds {
		if x.ReferenceID == ref {
			return x, nil
		}
	}
	return domain.Refund{}, fmt.Errorf("memory: refund reference %s: %w", ref, domain.ErrNotFound)
}

// RefundsOf: helper test — refund milik invoice (urutan bebas).
func (l *Ledger) RefundsOf(paymentRequestID uuid.UUID) []domain.Refund {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []domain.Refund
	for _, x := range l.refunds {
		if x.PaymentRequestID == paymentRequestID {
			out = append(out, x)
		}
	}
	return out
}

// RefundRepository: riwayat refund (setara query ListRefunds: JOIN merchant & invoice).
type RefundRepository struct{ l *Ledger }

var _ domain.RefundReader = RefundRepository{}

func (l *Ledger) Refunds() RefundRepository { return RefundRepository{l: l} }

func (r RefundRepository) ListRefunds(ctx context.Context, f domain.RefundFilter) ([]domain.RefundListItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		return nil, fmt.Errorf("memory: list refunds: limit %d tidak valid", f.Limit)
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	var out []domain.RefundListItem
	for _, rf := range r.l.refunds {
		if f.MerchantID != nil && rf.MerchantID != *f.MerchantID || f.Status != nil && rf.Status != *f.Status {
			continue
		}
		out = append(out, domain.RefundListItem{
			Refund:             rf,
			MerchantName:       r.l.merchants[rf.MerchantID].BusinessName,
			PaymentDescription: r.l.payments[rf.PaymentRequestID].Description,
		})
	}
	return newestFirst(out, func(x domain.RefundListItem) (time.Time, uuid.UUID) { return x.ProcessedAt, x.ID }, f.After, f.Limit), nil
}
