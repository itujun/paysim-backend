package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	errPaymentCheck      = errors.New("memory: melanggar CHECK payment_requests")
	errPaymentMerchantFK = errors.New("memory: melanggar FK payment_requests.merchant_id")
	errPaymentPK         = errors.New("memory: melanggar PRIMARY KEY payment_requests")
)

// PaymentRequestRepository menyimpan invoice di Ledger yang sama dengan merchant & wallet.
// Meniru constraint migrasi 000009.
type PaymentRequestRepository struct {
	l *Ledger
}

var _ domain.PaymentRequestRepository = PaymentRequestRepository{}

func (l *Ledger) PaymentRequests() PaymentRequestRepository { return PaymentRequestRepository{l: l} }

func (r PaymentRequestRepository) Create(ctx context.Context, p domain.PaymentRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	return r.l.insertPayment(p)
}

// insertPayment meniru constraint 000009. Pemanggil memegang mu.
func (l *Ledger) insertPayment(p domain.PaymentRequest) error {
	paid := p.Status == domain.PaymentPaid || p.Status == domain.PaymentRefunded
	switch {
	case p.Amount <= 0, p.CallbackURL == "", !slices.Contains(domain.PaymentStatuses(), p.Status),
		p.Description != nil && (*p.Description == "" || utf8.RuneCountInString(*p.Description) > 255),
		!p.ExpiresAt.After(p.CreatedAt),
		(p.PaidAt == nil) != (p.PaidByUserID == nil), paid != (p.PaidAt != nil):
		return fmt.Errorf("%w: %+v", errPaymentCheck, p)
	}
	if _, ok := l.merchants[p.MerchantID]; !ok {
		// Setara repo Postgres yang menerjemahkan pelanggaran FK merchant → ErrNotFound.
		return fmt.Errorf("%w: %w", errPaymentMerchantFK, domain.ErrNotFound)
	}
	if _, ok := l.payments[p.ID]; ok {
		return errPaymentPK
	}
	l.payments[p.ID] = p
	return nil
}

// Get: helper test (setara SELECT manual).
func (r PaymentRequestRepository) Get(id uuid.UUID) (domain.PaymentRequest, bool) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	p, ok := r.l.payments[id]
	return p, ok
}

// Count: helper test — jumlah invoice tersimpan.
func (r PaymentRequestRepository) Count() int {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	return len(r.l.payments)
}

func (r PaymentRequestRepository) GetByID(ctx context.Context, id uuid.UUID) (domain.PaymentRequest, error) {
	if err := ctx.Err(); err != nil {
		return domain.PaymentRequest{}, err
	}
	p, ok := r.Get(id)
	if !ok {
		return domain.PaymentRequest{}, fmt.Errorf("memory: payment request %s: %w", id, domain.ErrNotFound)
	}
	return p, nil
}
