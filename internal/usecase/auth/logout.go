package auth

import (
	"context"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// Logout mencabut sesi (family) tempat refresh token itu berada. Idempoten: token kosong,
// tidak dikenal, atau sudah dicabut tetap sukses — tujuan pengguna (keluar) sudah tercapai,
// dan logout tidak boleh memicu alarm reuse.
//
// Access token yang sudah terbit tetap berlaku sampai kedaluwarsa (maks. 15 menit) karena
// stateless; yang dicabut adalah kemampuan memperpanjang sesi.
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	return s.refreshTokens.RevokeFamilyByTokenHash(ctx, randtoken.Hash(refreshToken))
}

// LogoutAll mencabut semua sesi milik user di semua perangkat (mis. curiga akun dibobol).
func (s *Service) LogoutAll(ctx context.Context, userID uuid.UUID) error {
	return s.refreshTokens.RevokeAllForUser(ctx, userID)
}
