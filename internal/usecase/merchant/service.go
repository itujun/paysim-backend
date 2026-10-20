// Package merchant berisi pengaturan merchant dari dashboard (JWT): secret webhook (T2.6),
// API key, dan callback URL default (US5.3). Hanya lewat dashboard — API key yang bocor tidak
// bisa dipakai untuk merotasi dirinya sendiri dan mengunci pemiliknya.
package merchant

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/apikey"
	"github.com/itujun/paysim-backend/internal/usecase/callbackurl"
	"github.com/itujun/paysim-backend/internal/usecase/webhooksecret"
)

// ErrMerchantMissing: principal merchant tanpa baris merchants (inkonsistensi data) → 500.
var ErrMerchantMissing = errors.New("merchant: user merchant tidak punya profil merchant (inkonsistensi data)")

type Deps struct {
	Merchants domain.MerchantReader
	Settings  domain.MerchantSettingsRepository
	Secrets   domain.SecretCipher
}

type Config struct {
	// RequireHTTPSCallback: callback wajib https (production), sama dengan register.
	RequireHTTPSCallback bool
}

type Service struct {
	merchants domain.MerchantReader
	settings  domain.MerchantSettingsRepository
	secrets   domain.SecretCipher
	cfg       Config
}

func NewService(d Deps, cfg Config) *Service {
	return &Service{merchants: d.Merchants, settings: d.Settings, secrets: d.Secrets, cfg: cfg}
}

// activeMerchant: merchant milik pemanggil; akun nonaktif tidak boleh mengubah pengaturan.
func (s *Service) activeMerchant(ctx context.Context, userID uuid.UUID) (domain.Merchant, error) {
	m, err := s.merchants.GetByUserID(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Merchant{}, fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, userID)
	}
	if err != nil {
		return domain.Merchant{}, err
	}
	if !m.OwnerActive {
		return domain.Merchant{}, domain.ErrAccountInactive
	}
	return m, nil
}

// RotateSecret membuat secret webhook baru dan mengembalikan plaintext-nya SEKALI. Secret lama
// langsung tidak berlaku: webhook berikutnya (termasuk retry yang tertunda) ditandatangani dengan
// secret baru — merchant memperbarui konfigurasinya dulu.
func (s *Service) RotateSecret(ctx context.Context, userID uuid.UUID) (string, error) {
	m, err := s.activeMerchant(ctx, userID)
	if err != nil {
		return "", err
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

// RotateAPIKey membuat API key baru dan mengembalikan plaintext-nya SEKALI (server hanya
// menyimpan hash). Key lama langsung ditolak Payment API — jalan keluar bila key hilang/bocor.
func (s *Service) RotateAPIKey(ctx context.Context, userID uuid.UUID) (string, error) {
	m, err := s.activeMerchant(ctx, userID)
	if err != nil {
		return "", err
	}
	plain, hash := apikey.New()
	if err := s.settings.SetAPIKeyHash(ctx, m.ID, hash); err != nil {
		return "", err
	}
	return plain, nil
}

// UpdateCallbackURL mengganti callback default untuk invoice BARU. Invoice yang sudah dibuat dan
// event webhook yang sudah antre tetap memakai URL saat dibuat (tersimpan di barisnya).
func (s *Service) UpdateCallbackURL(ctx context.Context, userID uuid.UUID, raw string) (string, error) {
	url := strings.TrimSpace(raw)
	if url == "" {
		return "", domain.Invalid("callback_url", "wajib diisi")
	}
	if err := callbackurl.Validate(url, s.cfg.RequireHTTPSCallback); err != nil {
		return "", err
	}
	m, err := s.activeMerchant(ctx, userID)
	if err != nil {
		return "", err
	}
	if err := s.settings.SetCallbackURL(ctx, m.ID, url); err != nil {
		return "", err
	}
	return url, nil
}
