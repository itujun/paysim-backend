package auth

import (
	"context"
	"errors"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// ErrRefreshTokenInvalid: token kosong atau tidak dikenal (tidak pernah diterbitkan).
var ErrRefreshTokenInvalid = errors.New("auth: refresh token tidak valid")

// Refresh menukar refresh token dengan pasangan token baru (rotasi). Token lama langsung
// tidak berlaku; memakainya lagi dianggap pencurian dan mencabut seluruh sesi.
//
// Invarian penting: setelah Rotate COMMIT, tidak ada lagi operasi yang bisa gagal karena
// I/O. Seandainya ada (mis. query user terpisah yang timeout), token lama sudah revoked
// tapi token baru tidak pernah sampai ke klien → retry klien terbaca sebagai reuse →
// sesi sah ikut dicabut. Karena itu data pemilik diambil DI DALAM transaksi Rotate,
// dan yang tersisa di sini hanya menandatangani JWT (murni CPU).
func (s *Service) Refresh(ctx context.Context, refreshToken string) (*Session, error) {
	if refreshToken == "" {
		return nil, ErrRefreshTokenInvalid
	}

	nextPlain := randtoken.New(refreshTokenPrefix)
	rot, err := s.refreshTokens.Rotate(ctx, randtoken.Hash(refreshToken), randtoken.Hash(nextPlain), s.now())
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return nil, ErrRefreshTokenInvalid
	case err != nil:
		return nil, err // domain.ErrRefreshTokenReused / ErrRefreshTokenExpired / ErrAccountInactive / infra
	}

	// Owner berasal dari transaksi yang sama → role & status terbaru, bukan dari klaim lama.
	return s.newSession(&rot.Owner, nextPlain, rot.Next.ExpiresAt)
}
