package memory

import (
	"bytes"
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// MerchantRepository membaca merchant di Ledger (tempat saldo merchant dimutasi di Fase 2).
type MerchantRepository struct {
	l *Ledger
}

var _ domain.MerchantReader = MerchantRepository{}

func (l *Ledger) Merchants() MerchantRepository { return MerchantRepository{l: l} }

func (r MerchantRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (domain.Merchant, error) {
	if err := ctx.Err(); err != nil {
		return domain.Merchant{}, err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	return r.l.merchantOf(userID)
}

func (r MerchantRepository) GetByAPIKeyHash(ctx context.Context, hash string) (domain.Merchant, error) {
	if err := ctx.Err(); err != nil {
		return domain.Merchant{}, err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	for _, m := range r.l.merchants {
		if m.APIKeyHash == hash {
			return m, nil
		}
	}
	return domain.Merchant{}, fmt.Errorf("memory: merchant api key: %w", domain.ErrNotFound)
}

// merchantOf: merchant milik userID. Pemanggil memegang mu.
func (l *Ledger) merchantOf(userID uuid.UUID) (domain.Merchant, error) {
	for _, m := range l.merchants {
		if m.UserID == userID {
			return m, nil
		}
	}
	return domain.Merchant{}, fmt.Errorf("memory: merchant user %s: %w", userID, domain.ErrNotFound)
}

// addMerchant dipanggil UserRepository.CreateWithMerchant (pemilik baru selalu aktif).
func (l *Ledger) addMerchant(m domain.Merchant) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m.OwnerActive = true
	l.merchants[m.ID] = m
}

var _ domain.MerchantSettingsRepository = MerchantRepository{}

func (r MerchantRepository) SetWebhookSecret(ctx context.Context, merchantID uuid.UUID, enc []byte) error {
	return r.update(ctx, merchantID, func(m *domain.Merchant) { m.WebhookSecretEnc = bytes.Clone(enc) })
}

func (r MerchantRepository) SetAPIKeyHash(ctx context.Context, merchantID uuid.UUID, hash string) error {
	return r.update(ctx, merchantID, func(m *domain.Merchant) { m.APIKeyHash = hash })
}

func (r MerchantRepository) SetCallbackURL(ctx context.Context, merchantID uuid.UUID, url string) error {
	return r.update(ctx, merchantID, func(m *domain.Merchant) { m.CallbackURL = url })
}

func (r MerchantRepository) update(ctx context.Context, merchantID uuid.UUID, fn func(*domain.Merchant)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	m, ok := r.l.merchants[merchantID]
	if !ok {
		return fmt.Errorf("memory: merchant %s: %w", merchantID, domain.ErrNotFound)
	}
	fn(&m)
	r.l.merchants[merchantID] = m
	return nil
}
