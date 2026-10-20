package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var (
	errMerchantFK       = errors.New("memory: melanggar FK transactions.merchant_id")
	errPaymentFK        = errors.New("memory: melanggar FK transactions.payment_request_id")
	errPaymentTypeDup   = errors.New("memory: melanggar UNIQUE uq_transactions_payment_request_type")
	errParentNotLocked  = errors.New("memory: insert entri ledger sebelum induknya (invoice/merchant) dikunci tx ini (konvensi kunci induk dulu)")
	errNegativeMerchant = errors.New("memory: melanggar CHECK merchants.balance >= 0")
)

// paymentScope & merchantScope: Repos invoice/merchant milik satu WithinTx. Tipe terpisah dari
// txScope karena nama method (UpdateStatus, UpdateBalance, LockByID) bentrok dengan repo topup/wallet.
type paymentScope struct{ s *txScope }

type merchantScope struct{ s *txScope }

var (
	_ domain.PaymentRequestTxRepository = paymentScope{}
	_ domain.MerchantTxRepository       = merchantScope{}
)

func (p paymentScope) LockByID(_ context.Context, id uuid.UUID) (domain.PaymentRequest, error) {
	s := p.s
	if err := s.enter(); err != nil {
		return domain.PaymentRequest{}, err
	}
	if err := s.takeRank(rankPayment, "lock payment request"); err != nil {
		return domain.PaymentRequest{}, err
	}
	pr, ok := s.l.payments[id]
	if !ok {
		return domain.PaymentRequest{}, fmt.Errorf("memory: payment request %s: %w", id, domain.ErrNotFound)
	}
	if s.lockedPayments == nil {
		s.lockedPayments = map[uuid.UUID]bool{}
	}
	s.lockedPayments[id] = true
	return pr, nil
}

// UpdateStatus meniru CHECK status & chk_payment_requests_paid.
func (p paymentScope) UpdateStatus(_ context.Context, pr domain.PaymentRequest) error {
	s := p.s
	if err := s.enter(); err != nil {
		return err
	}
	cur, ok := s.l.payments[pr.ID]
	if !ok {
		return fmt.Errorf("memory: payment request %s: %w", pr.ID, domain.ErrNotFound)
	}
	cur.Status, cur.PaidByUserID, cur.PaidAt, cur.UpdatedAt = pr.Status, pr.PaidByUserID, pr.PaidAt, pr.UpdatedAt
	paid := cur.Status == domain.PaymentPaid || cur.Status == domain.PaymentRefunded
	if !slices.Contains(domain.PaymentStatuses(), cur.Status) ||
		(cur.PaidAt == nil) != (cur.PaidByUserID == nil) || paid != (cur.PaidAt != nil) {
		return fmt.Errorf("%w: %+v", errPaymentCheck, cur)
	}
	s.l.payments[pr.ID] = cur
	return nil
}

func (m merchantScope) LockByID(_ context.Context, id uuid.UUID) (domain.Merchant, error) {
	s := m.s
	if err := s.enter(); err != nil {
		return domain.Merchant{}, err
	}
	if err := s.takeRank(rankMerchant, "lock merchant"); err != nil {
		return domain.Merchant{}, err
	}
	mr, ok := s.l.merchants[id]
	if !ok {
		return domain.Merchant{}, fmt.Errorf("memory: merchant %s: %w", id, domain.ErrNotFound)
	}
	if s.lockedMerchants == nil {
		s.lockedMerchants = map[uuid.UUID]bool{}
	}
	s.lockedMerchants[id] = true
	return mr, nil
}

func (m merchantScope) UpdateBalance(_ context.Context, id uuid.UUID, newBalance domain.Money) error {
	s := m.s
	if err := s.enter(); err != nil {
		return err
	}
	mr, ok := s.l.merchants[id]
	if !ok {
		return fmt.Errorf("memory: merchant %s: %w", id, domain.ErrNotFound)
	}
	if newBalance < 0 {
		return errNegativeMerchant
	}
	mr.Balance, mr.UpdatedAt = newBalance, time.Now()
	s.l.merchants[id] = mr
	return nil
}

// checkInvoiceEntry: FK merchant/invoice, UNIQUE (payment_request_id, type), dan guard "induk
// sudah dikunci tx ini" untuk entri merchant & entri ber-invoice. Pemanggil memegang mu.
func (s *txScope) checkInvoiceEntry(t domain.Transaction) error {
	if t.MerchantID != nil {
		if _, ok := s.l.merchants[*t.MerchantID]; !ok {
			return errMerchantFK
		}
		if !s.lockedMerchants[*t.MerchantID] {
			return fmt.Errorf("%w: merchant %s", errParentNotLocked, *t.MerchantID)
		}
	}
	if t.PaymentRequestID == nil {
		return nil
	}
	if _, ok := s.l.payments[*t.PaymentRequestID]; !ok {
		return errPaymentFK
	}
	if !s.lockedPayments[*t.PaymentRequestID] {
		return fmt.Errorf("%w: payment request %s", errParentNotLocked, *t.PaymentRequestID)
	}
	for _, e := range s.l.entries {
		if e.PaymentRequestID != nil && *e.PaymentRequestID == *t.PaymentRequestID && e.Type == t.Type {
			return errPaymentTypeDup
		}
	}
	return nil
}

func (s *txScope) FindByPaymentRequest(_ context.Context, paymentRequestID uuid.UUID, typ domain.TransactionType) (domain.Transaction, error) {
	if err := s.enter(); err != nil {
		return domain.Transaction{}, err
	}
	for _, t := range s.l.entries {
		if t.PaymentRequestID != nil && *t.PaymentRequestID == paymentRequestID && t.Type == typ {
			return t, nil
		}
	}
	return domain.Transaction{}, fmt.Errorf("memory: %s transaction of payment request %s: %w", typ, paymentRequestID, domain.ErrNotFound)
}

func (r MerchantRepository) GetByID(ctx context.Context, id uuid.UUID) (domain.Merchant, error) {
	if err := ctx.Err(); err != nil {
		return domain.Merchant{}, err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	m, ok := r.l.merchants[id]
	if !ok {
		return domain.Merchant{}, fmt.Errorf("memory: merchant %s: %w", id, domain.ErrNotFound)
	}
	return m, nil
}

// EntriesOfPayment: helper test — entri ledger milik invoice (urut sesuai insert).
func (l *Ledger) EntriesOfPayment(paymentRequestID uuid.UUID) []domain.Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(l.entries), func(t domain.Transaction) bool {
		return t.PaymentRequestID == nil || *t.PaymentRequestID != paymentRequestID
	})
}

// MerchantBalance: helper test.
func (l *Ledger) MerchantBalance(id uuid.UUID) domain.Money {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.merchants[id].Balance
}

// SetMerchantBalance: helper test (setara UPDATE manual), mis. saldo dekat MaxMoney.
func (l *Ledger) SetMerchantBalance(id uuid.UUID, b domain.Money) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.merchants[id]
	m.Balance = b
	l.merchants[id] = m
}

// EntriesOfMerchant: helper test — entri ledger merchant urut sesuai insert (= created_at, id).
func (l *Ledger) EntriesOfMerchant(merchantID uuid.UUID) []domain.Transaction {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(l.entries), func(t domain.Transaction) bool {
		return t.MerchantID == nil || *t.MerchantID != merchantID
	})
}

// SetWalletBalance: helper test (setara UPDATE manual), mis. saldo wallet dekat MaxMoney.
func (l *Ledger) SetWalletBalance(walletID uuid.UUID, b domain.Money) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.wallets[walletID]
	w.Balance = b
	l.wallets[walletID] = w
}
