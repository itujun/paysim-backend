package payment

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/keyset"
)

// Ukuran halaman daftar invoice dashboard merchant.
const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

// MerchantProfile: profil & saldo merchant pemanggil (dashboard). Akun nonaktif tetap boleh
// membaca — hanya mutasi yang ditolak (sama dengan saldo wallet).
func (s *Service) MerchantProfile(ctx context.Context, merchantUserID uuid.UUID) (domain.Merchant, error) {
	m, err := s.merchants.GetByUserID(ctx, merchantUserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Merchant{}, fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, merchantUserID)
	}
	return m, err
}

type ListInput struct {
	MerchantUserID uuid.UUID
	Limit          *int   // nil = DefaultListLimit
	Cursor         string // "" = halaman pertama
}

type ListResult struct {
	Items      []domain.MerchantPayment
	NextCursor string // "" = halaman terakhir
}

// ListForMerchant: invoice milik merchant pemanggil, terbaru dulu, keyset pagination. Status
// efektif: pending yang lewat batas dikembalikan expired (scanner T2.3 bisa terlambat).
func (s *Service) ListForMerchant(ctx context.Context, in ListInput) (ListResult, error) {
	f := domain.MerchantPaymentFilter{Limit: DefaultListLimit}
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxListLimit {
			return ListResult{}, domain.Invalid("limit", "harus antara 1 dan %d", MaxListLimit)
		}
		f.Limit = *in.Limit
	}
	if in.Cursor != "" {
		c, err := keyset.Decode(in.Cursor)
		if err != nil {
			return ListResult{}, err
		}
		f.After = &c
	}
	m, err := s.MerchantProfile(ctx, in.MerchantUserID)
	if err != nil {
		return ListResult{}, err
	}
	limit := f.Limit
	f.Limit++ // satu baris ekstra = penanda halaman berikutnya
	rows, err := s.payments.ListForMerchant(ctx, m.ID, f)
	if err != nil {
		return ListResult{}, err
	}
	now := s.now()
	for i := range rows {
		if rows[i].IsExpired(now) {
			rows[i].Status = domain.PaymentExpired
		}
	}
	page, next := keyset.Page(rows, limit, func(p domain.MerchantPayment) domain.Cursor {
		return domain.Cursor{CreatedAt: p.CreatedAt, ID: p.ID}
	})
	return ListResult{Items: page, NextCursor: next}, nil
}
