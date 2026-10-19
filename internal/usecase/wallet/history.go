package wallet

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/keyset"
)

// Batas ukuran halaman riwayat. Maksimum membatasi biaya satu request (baris + JOIN pasangan).
const (
	DefaultHistoryLimit = 20
	MaxHistoryLimit     = 100
)

// HistoryInput: Limit nil = DefaultHistoryLimit; Cursor "" = halaman pertama; Types kosong = semua.
// Rentang waktu [From, To) — zona waktu ditentukan klien lewat offset RFC3339.
type HistoryInput struct {
	UserID uuid.UUID // dari access token, bukan input klien (anti-IDOR)
	Limit  *int
	Cursor string
	Types  []domain.TransactionType
	From   *time.Time
	To     *time.Time
}

// HistoryResult: NextCursor "" = tidak ada halaman berikutnya.
type HistoryResult struct {
	Items      []domain.WalletTransaction
	NextCursor string
}

// ListTransactions mengembalikan riwayat wallet milik userID, terbaru dulu, keyset pagination.
// Akun nonaktif tetap boleh membaca riwayat (sama seperti saldo) — hanya mutasi yang ditolak.
func (s *Service) ListTransactions(ctx context.Context, in HistoryInput) (HistoryResult, error) {
	f, err := historyFilter(in)
	if err != nil {
		return HistoryResult{}, err
	}
	w, err := s.GetBalance(ctx, in.UserID)
	if err != nil {
		return HistoryResult{}, err
	}

	limit := f.Limit
	f.Limit++ // satu baris ekstra = penanda masih ada halaman berikutnya, tanpa COUNT(*)
	items, err := s.transactions.ListByWallet(ctx, w.ID, f)
	if err != nil {
		return HistoryResult{}, err
	}
	page, next := keyset.Page(items, limit, func(t domain.WalletTransaction) domain.Cursor {
		return domain.Cursor{CreatedAt: t.CreatedAt, ID: t.ID}
	})
	return HistoryResult{Items: page, NextCursor: next}, nil
}

// historyFilter memvalidasi input → filter repository. Error pertama yang ditemukan dikembalikan.
func historyFilter(in HistoryInput) (domain.TransactionFilter, error) {
	f := domain.TransactionFilter{Limit: DefaultHistoryLimit, From: in.From, To: in.To}
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxHistoryLimit {
			return f, domain.Invalid("limit", "harus antara 1 dan %d", MaxHistoryLimit)
		}
		f.Limit = *in.Limit
	}
	for _, t := range in.Types {
		// Tipe milik merchant (payment_in, refund_out) tidak pernah ada di wallet: ditolak agar
		// klien tahu filternya salah, bukan menerima daftar kosong yang menyesatkan.
		if !t.WalletOwned() {
			return f, domain.Invalid("type", "tipe %q tidak dikenal", t)
		}
		if !slices.Contains(f.Types, t) {
			f.Types = append(f.Types, t)
		}
	}
	if in.From != nil && in.To != nil && !in.From.Before(*in.To) {
		return f, domain.Invalid("from", "harus sebelum to")
	}
	if in.Cursor != "" {
		c, err := keyset.Decode(in.Cursor)
		if err != nil {
			return f, err
		}
		f.After = &c
	}
	return f, nil
}
