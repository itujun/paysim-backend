package domain

import (
	"context"
	"errors"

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
