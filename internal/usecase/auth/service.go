// Package auth berisi logika bisnis autentikasi: register, login, refresh, logout.
package auth

import (
	"github.com/itujun/paysim-backend/internal/domain"
)

// PasswordHasher adalah port ke algoritma hashing (implementasi: pkg/password, Argon2id).
// Didefinisikan di sini — sisi pemakai — agar test bisa memakai fake yang cepat.
type PasswordHasher interface {
	Hash(plain string) string
}

type Config struct {
	// RequireHTTPSCallback menolak callback URL http:// (aktif di production).
	RequireHTTPSCallback bool
}

type Service struct {
	users  domain.UserRepository
	hasher PasswordHasher
	cfg    Config
}

func NewService(users domain.UserRepository, hasher PasswordHasher, cfg Config) *Service {
	return &Service{users: users, hasher: hasher, cfg: cfg}
}
