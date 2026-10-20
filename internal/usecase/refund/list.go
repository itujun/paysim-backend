package refund

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/keyset"
)

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

// QueryInput: parameter daftar refund dari klien (belum divalidasi).
type QueryInput struct {
	Status string // "" = semua; succeeded | failed
	Limit  *int
	Cursor string
}

type ListResult struct {
	Items      []domain.RefundListItem
	NextCursor string // "" = halaman terakhir
}

// Query: daftar refund terbaru dulu (keyset processed_at, id). merchantID nil = semua merchant
// (panel admin). Dipakai riwayat merchant (List) dan admin — satu aturan validasi.
func Query(ctx context.Context, r domain.RefundReader, merchantID *uuid.UUID, in QueryInput) (ListResult, error) {
	f := domain.RefundFilter{MerchantID: merchantID}
	var err error
	if f.Limit, f.After, err = keyset.ParsePage(in.Limit, in.Cursor, DefaultListLimit, MaxListLimit); err != nil {
		return ListResult{}, err
	}
	if in.Status != "" {
		st := domain.RefundStatus(in.Status)
		if !st.Valid() {
			return ListResult{}, domain.Invalid("status", "harus succeeded atau failed")
		}
		f.Status = &st
	}
	limit := f.Limit
	f.Limit++
	rows, err := r.ListRefunds(ctx, f)
	if err != nil {
		return ListResult{}, err
	}
	page, next := keyset.Page(rows, limit, func(x domain.RefundListItem) domain.Cursor {
		return domain.Cursor{CreatedAt: x.ProcessedAt, ID: x.ID}
	})
	return ListResult{Items: page, NextCursor: next}, nil
}

// List: riwayat refund merchant pemanggil (US5.4), termasuk yang gagal. Akun nonaktif tetap
// boleh membaca (sama dengan daftar invoice).
func (s *Service) List(ctx context.Context, merchantUserID uuid.UUID, in QueryInput) (ListResult, error) {
	m, err := s.merchants.GetByUserID(ctx, merchantUserID)
	if errors.Is(err, domain.ErrNotFound) {
		return ListResult{}, fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, merchantUserID)
	}
	if err != nil {
		return ListResult{}, err
	}
	return Query(ctx, s.refunds, &m.ID, in)
}
