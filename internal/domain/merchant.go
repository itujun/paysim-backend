package domain

import (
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
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
