package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// RefreshToken adalah token opaque sekali pakai untuk menerbitkan access token baru.
// Setiap rotasi menghasilkan token baru dengan FamilyID yang sama (satu family = satu sesi login).
// Jika token yang sudah di-revoke dipakai lagi (reuse), seluruh family di-revoke.
type RefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	FamilyID  uuid.UUID
	TokenHash string // SHA-256 hex, bukan plaintext
	ExpiresAt time.Time
	Revoked   bool
	CreatedAt time.Time
}

func (t RefreshToken) IsExpired(now time.Time) bool { return !now.Before(t.ExpiresAt) }

// RefreshTokenRepository menyimpan refresh token (hanya hash-nya).
type RefreshTokenRepository interface {
	// Create menyimpan token baru; mengisi ID & CreatedAt pada t.
	Create(ctx context.Context, t *RefreshToken) error
}
