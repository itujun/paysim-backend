package domain

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Role menentukan hak akses (RBAC). Nilainya sama persis dengan CHECK constraint users.role.
type Role string

const (
	RoleUser     Role = "user"
	RoleMerchant Role = "merchant"
	RoleAdmin    Role = "admin"
)

func (r Role) Valid() bool {
	switch r {
	case RoleUser, RoleMerchant, RoleAdmin:
		return true
	}
	return false
}

// NormalizeEmail: trim + lowercase, supaya "Budi@Mail.com" dan "budi@mail.com" dianggap akun
// yang sama (UNIQUE di DB bersifat case-sensitive). Dipakai usecase auth dan kunci rate limit
// login per email — keduanya wajib menghasilkan bentuk yang sama.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// User adalah akun login dashboard (email + password → JWT).
// role=user berpasangan 1:1 dengan wallet, role=merchant 1:1 dengan Merchant.
type User struct {
	ID           uuid.UUID
	Email        string // selalu lowercase & ter-trim
	PasswordHash string // Argon2id dalam format PHC, tidak pernah plaintext
	Role         Role
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// UserRepository menyimpan & membaca User.
// Method Create* bersifat atomik: user beserta pasangan 1:1-nya dibuat dalam satu
// transaksi, sehingga tidak pernah ada user tanpa wallet/merchant.
type UserRepository interface {
	// CreateWithWallet membuat user role=user beserta wallet bersaldo 0.
	// Mengisi ID & timestamp pada u. Mengembalikan ErrEmailAlreadyExists jika email dipakai.
	CreateWithWallet(ctx context.Context, u *User) error
	// CreateWithMerchant membuat user role=merchant beserta baris merchants.
	// Mengisi ID & timestamp pada u dan m. Mengembalikan ErrEmailAlreadyExists jika email dipakai.
	CreateWithMerchant(ctx context.Context, u *User, m *Merchant) error
	// GetByEmail mengembalikan ErrNotFound jika tidak ada.
	GetByEmail(ctx context.Context, email string) (*User, error)
	// GetByID mengembalikan ErrNotFound jika tidak ada.
	GetByID(ctx context.Context, id uuid.UUID) (*User, error)
}
