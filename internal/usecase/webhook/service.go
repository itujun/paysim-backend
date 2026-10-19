// Package webhook berisi logika webhook keluar PaySim → merchant: secret per merchant (T2.6),
// outbox & pengiriman (T2.7–T2.8).
package webhook

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/webhooksecret"
)

// ErrMerchantMissing: principal merchant tanpa baris merchants (inkonsistensi data) → 500.
var ErrMerchantMissing = errors.New("webhook: user merchant tidak punya profil merchant (inkonsistensi data)")

type Deps struct {
	Merchants domain.MerchantReader
	Settings  domain.MerchantSettingsRepository
	Secrets   domain.SecretCipher
}

type Service struct {
	merchants domain.MerchantReader
	settings  domain.MerchantSettingsRepository
	secrets   domain.SecretCipher
}

func NewService(d Deps) *Service {
	return &Service{merchants: d.Merchants, settings: d.Settings, secrets: d.Secrets}
}

// RotateSecret membuat secret webhook baru untuk merchant pemanggil dan mengembalikan
// plaintext-nya SEKALI. Secret lama langsung tidak berlaku: webhook berikutnya (termasuk retry
// yang tertunda) ditandatangani dengan secret baru — merchant memperbarui konfigurasinya dulu.
func (s *Service) RotateSecret(ctx context.Context, merchantUserID uuid.UUID) (string, error) {
	m, err := s.merchants.GetByUserID(ctx, merchantUserID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, merchantUserID)
	}
	if err != nil {
		return "", err
	}
	if !m.OwnerActive {
		return "", domain.ErrAccountInactive
	}
	plain, enc, err := webhooksecret.New(s.secrets)
	if err != nil {
		return "", err
	}
	if err := s.settings.SetWebhookSecret(ctx, m.ID, enc); err != nil {
		return "", err
	}
	return plain, nil
}
