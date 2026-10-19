package memory

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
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

// ExpireDue memakai domain.PaymentRequest.Expire (satu sumber aturan). Tidak ada lock baris di
// memory: tx yang sedang berjalan memegang mutex global, jadi ExpireDue menunggunya.
func (r PaymentRequestRepository) ExpireDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if limit <= 0 {
		return 0, fmt.Errorf("memory: expire due: limit %d di luar rentang", limit)
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	due := slices.SortedFunc(maps.Values(r.l.payments), func(a, b domain.PaymentRequest) int {
		return a.ExpiresAt.Compare(b.ExpiresAt)
	})
	n := 0
	for _, p := range due {
		if n == limit {
			break
		}
		if p.Expire(now) {
			r.l.payments[p.ID] = p
			n++
		}
	}
	return n, nil
}

// Put: helper test — menimpa invoice (setara UPDATE manual), mis. menandai paid sebelum checkout ada.
func (r PaymentRequestRepository) Put(p domain.PaymentRequest) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	r.l.payments[p.ID] = p
}

func (r PaymentRequestRepository) ListForMerchant(ctx context.Context, merchantID uuid.UUID, f domain.MerchantPaymentFilter) ([]domain.MerchantPayment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		return nil, fmt.Errorf("memory: list payment requests: limit %d tidak valid", f.Limit)
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	newestFirst := func(at1 time.Time, id1 uuid.UUID, at2 time.Time, id2 uuid.UUID) int {
		return -compareKey(at1, id1, at2, id2)
	}
	var rows []domain.PaymentRequest
	for _, p := range r.l.payments {
		if p.MerchantID != merchantID {
			continue
		}
		// Keyset: hanya baris yang (created_at, id)-nya lebih kecil dari cursor.
		if f.After != nil && compareKey(p.CreatedAt, p.ID, f.After.CreatedAt, f.After.ID) >= 0 {
			continue
		}
		rows = append(rows, p)
	}
	slices.SortFunc(rows, func(a, b domain.PaymentRequest) int { return newestFirst(a.CreatedAt, a.ID, b.CreatedAt, b.ID) })
	out := make([]domain.MerchantPayment, 0, min(f.Limit, len(rows)))
	for _, p := range rows[:min(f.Limit, len(rows))] {
		item := domain.MerchantPayment{PaymentRequest: p}
		var last *domain.WebhookLog
		for _, w := range r.l.webhooks {
			if w.PaymentRequestID != nil && *w.PaymentRequestID == p.ID &&
				(last == nil || newestFirst(w.CreatedAt, w.ID, last.CreatedAt, last.ID) < 0) {
				last = &w
			}
		}
		if last != nil {
			item.LastWebhook = &domain.WebhookSummary{EventType: last.EventType, Status: last.Status, AttemptCount: last.AttemptCount}
		}
		out = append(out, item)
	}
	return out, nil
}
