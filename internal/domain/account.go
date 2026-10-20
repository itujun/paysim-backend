package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrAdminAccountProtected: akun admin tidak bisa dinonaktifkan lewat panel admin (mencegah admin
// mengunci dirinya sendiri / admin lain; dikelola langsung oleh operator lewat CLI/DB).
var ErrAdminAccountProtected = errors.New("domain: akun admin tidak bisa diubah lewat panel")

// Account: user beserta pasangan 1:1-nya (wallet untuk role user, merchant untuk role merchant)
// — tampilan panel admin (US5.5).
type Account struct {
	User
	Wallet   *AccountWallet   // role user
	Merchant *AccountMerchant // role merchant
}

type AccountWallet struct {
	ID      uuid.UUID
	Balance Money
}

type AccountMerchant struct {
	ID           uuid.UUID
	BusinessName string
	Balance      Money
}

// AccountFilter: kriteria daftar akun yang SUDAH divalidasi usecase.
type AccountFilter struct {
	Role          *Role  // nil = semua role
	EmailContains string // "" = tanpa filter; dicocokkan pada email (lowercase)
	After         *Cursor
	Limit         int
}

// AccountRepository: operasi panel admin atas akun.
type AccountRepository interface {
	// ListAccounts: akun terbaru dulu (keyset created_at, id), paling banyak f.Limit baris.
	ListAccounts(ctx context.Context, f AccountFilter) ([]Account, error)
	// SetActive mengubah users.is_active dalam satu tx yang mengunci baris users lebih dulu
	// (urutan kanonik users → refresh_tokens); menonaktifkan sekaligus mencabut SEMUA refresh
	// token user (sesi berakhir paling lambat saat access token habis, ≤ 15 menit). ErrNotFound
	// bila user tidak ada. Mengembalikan user setelah diubah.
	SetActive(ctx context.Context, userID uuid.UUID, active bool) (User, error)
	// CreateAdmin membuat user role=admin (tanpa wallet/merchant). ErrEmailAlreadyExists bila dipakai.
	CreateAdmin(ctx context.Context, u *User) error
}

// AdminTransactionFilter: kriteria daftar ledger panel admin (US5.1) yang SUDAH divalidasi.
type AdminTransactionFilter struct {
	Types      []TransactionType // kosong = semua
	WalletID   *uuid.UUID
	MerchantID *uuid.UUID
	From       *time.Time // inklusif
	To         *time.Time // eksklusif
	After      *Cursor
	Limit      int
}

// AdminTransaction: entri ledger + email pemilik (wallet atau merchant).
type AdminTransaction struct {
	Transaction
	OwnerEmail string
}

// AdminWebhookFilter: kriteria daftar webhook panel admin (US5.2).
type AdminWebhookFilter struct {
	Status     *WebhookStatus
	MerchantID *uuid.UUID
	After      *Cursor
	Limit      int
}

// AdminWebhook: event webhook + nama bisnis merchant tujuan.
type AdminWebhook struct {
	WebhookLog
	MerchantName string
}

// ErrWebhookNotRetryable: retry manual hanya untuk event `failed` — `retrying` sudah dijadwalkan
// (dan bisa sedang dipegang worker: memaksanya = risiko kirim ganda serentak), `delivered` selesai.
var ErrWebhookNotRetryable = errors.New("domain: webhook tidak bisa di-retry manual")

// AdminReader: data lintas pengguna untuk panel admin (baca saja kecuali RetryWebhook).
type AdminReader interface {
	ListTransactions(ctx context.Context, f AdminTransactionFilter) ([]AdminTransaction, error)
	ListWebhooks(ctx context.Context, f AdminWebhookFilter) ([]AdminWebhook, error)
	// RetryWebhook: event `failed` → `retrying`, next_retry_at = now = SATU percobaan tambahan.
	// attempt_count TIDAK di-reset: ia token lease SaveResult — reset membuka ABA dengan worker
	// basi yang memegang nomor percobaan lama. Karena attempt_count ≥ MaxAttempts, kegagalan
	// berikutnya langsung failed lagi. Bukan failed → ErrWebhookNotRetryable; tidak ada → ErrNotFound.
	RetryWebhook(ctx context.Context, id uuid.UUID, now time.Time) (WebhookLog, error)
}
