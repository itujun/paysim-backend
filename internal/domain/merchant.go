package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Merchant adalah profil bisnis milik User ber-role merchant.
// Akses Payment API memakai API key (server-to-server), terpisah dari login dashboard (JWT).
type Merchant struct {
	ID           uuid.UUID
	UserID       uuid.UUID
	BusinessName string
	APIKeyHash   string // SHA-256 hex dari API key; plaintext hanya ditampilkan sekali saat register
	CallbackURL  string
	Balance      Money
	// OwnerActive: users.is_active pemilik merchant (dibaca di query yang sama, JOIN users).
	// Selalu terisi dari jalur baca MerchantReader; tidak bermakna pada hasil CreateWithMerchant.
	OwnerActive bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MerchantReader membaca merchant di luar transaksi saldo. ErrNotFound bila tidak ada.
type MerchantReader interface {
	// GetByUserID: merchant milik user (role merchant, 1:1) — jalur dashboard (JWT).
	GetByUserID(ctx context.Context, userID uuid.UUID) (Merchant, error)
	// GetByAPIKeyHash: lookup lewat index UNIQUE api_key_hash — jalur Payment API (API key).
	GetByAPIKeyHash(ctx context.Context, hash string) (Merchant, error)
}
