package admin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/keyset"
	"github.com/itujun/paysim-backend/internal/usecase/refund"
)

// ErrWebhookNotFound → 404.
var ErrWebhookNotFound = errors.New("admin: webhook tidak ditemukan")

// Notifier membangunkan dispatcher webhook setelah retry manual (worker.Signal).
type Notifier interface{ Notify() }

type TransactionsInput struct {
	Types      []domain.TransactionType
	WalletID   *uuid.UUID
	MerchantID *uuid.UUID
	From, To   *time.Time
	Limit      *int
	Cursor     string
}

type TransactionsResult struct {
	Items      []domain.AdminTransaction
	NextCursor string
}

// ListTransactions: seluruh ledger (US5.1). Filter "by user/merchant" = wallet_id / merchant_id
// (ID terlihat di daftar akun); satu entri hanya punya salah satu, jadi keduanya sekaligus ditolak.
func (s *Service) ListTransactions(ctx context.Context, in TransactionsInput) (TransactionsResult, error) {
	f := domain.AdminTransactionFilter{Limit: DefaultListLimit, WalletID: in.WalletID, MerchantID: in.MerchantID, From: in.From, To: in.To}
	for _, t := range in.Types {
		if !t.Valid() {
			return TransactionsResult{}, domain.Invalid("type", "tipe %q tidak dikenal", t)
		}
		if !slices.Contains(f.Types, t) {
			f.Types = append(f.Types, t)
		}
	}
	if in.WalletID != nil && in.MerchantID != nil {
		return TransactionsResult{}, domain.Invalid("wallet_id", "tidak bisa digabung dengan merchant_id")
	}
	if in.From != nil && in.To != nil && !in.From.Before(*in.To) {
		return TransactionsResult{}, domain.Invalid("from", "harus sebelum to")
	}
	if err := applyPage(&f.Limit, &f.After, in.Limit, in.Cursor); err != nil {
		return TransactionsResult{}, err
	}
	limit := f.Limit
	f.Limit++
	rows, err := s.reader.ListTransactions(ctx, f)
	if err != nil {
		return TransactionsResult{}, err
	}
	page, next := keyset.Page(rows, limit, func(t domain.AdminTransaction) domain.Cursor {
		return domain.Cursor{CreatedAt: t.CreatedAt, ID: t.ID}
	})
	return TransactionsResult{Items: page, NextCursor: next}, nil
}

type WebhooksInput struct {
	Status     string
	MerchantID *uuid.UUID
	Limit      *int
	Cursor     string
}

type WebhooksResult struct {
	Items      []domain.AdminWebhook
	NextCursor string
}

// ListWebhooks: status pengiriman webhook semua merchant (US5.2).
func (s *Service) ListWebhooks(ctx context.Context, in WebhooksInput) (WebhooksResult, error) {
	f := domain.AdminWebhookFilter{Limit: DefaultListLimit, MerchantID: in.MerchantID}
	if in.Status != "" {
		st := domain.WebhookStatus(in.Status)
		if !slices.Contains(domain.WebhookStatuses(), st) {
			return WebhooksResult{}, domain.Invalid("status", "harus pending, retrying, delivered, atau failed")
		}
		f.Status = &st
	}
	if err := applyPage(&f.Limit, &f.After, in.Limit, in.Cursor); err != nil {
		return WebhooksResult{}, err
	}
	limit := f.Limit
	f.Limit++
	rows, err := s.reader.ListWebhooks(ctx, f)
	if err != nil {
		return WebhooksResult{}, err
	}
	page, next := keyset.Page(rows, limit, func(w domain.AdminWebhook) domain.Cursor {
		return domain.Cursor{CreatedAt: w.CreatedAt, ID: w.ID}
	})
	return WebhooksResult{Items: page, NextCursor: next}, nil
}

// RetryWebhook: event failed dijadwalkan sekarang (satu percobaan tambahan) lalu dispatcher
// dibangunkan — pengiriman tetap lewat worker (lease, tanda tangan, SSRF), bukan dari request admin.
func (s *Service) RetryWebhook(ctx context.Context, id uuid.UUID) (domain.WebhookLog, error) {
	w, err := s.reader.RetryWebhook(ctx, id, s.now())
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return domain.WebhookLog{}, ErrWebhookNotFound
	case errors.Is(err, domain.ErrWebhookNotRetryable):
		return domain.WebhookLog{}, domain.ErrWebhookNotRetryable
	case err != nil:
		return domain.WebhookLog{}, fmt.Errorf("admin: retry webhook: %w", err)
	}
	s.notifier.Notify()
	return w, nil
}

// ListRefunds: semua refund (termasuk gagal) lintas merchant, opsional per merchant — aturan
// validasi sama dengan riwayat refund merchant.
func (s *Service) ListRefunds(ctx context.Context, merchantID *uuid.UUID, in refund.QueryInput) (refund.ListResult, error) {
	return refund.Query(ctx, s.refunds, merchantID, in)
}
