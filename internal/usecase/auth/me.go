package auth

import (
	"context"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// CurrentUser mengambil profil terbaru pemilik access token. Berbeda dengan middleware Auth
// (stateless), di sini DB dibaca — jadi akun yang baru dinonaktifkan langsung ditolak.
func (s *Service) CurrentUser(ctx context.Context, userID uuid.UUID) (*domain.User, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err // domain.ErrNotFound bila akun sudah tidak ada
	}
	if !u.IsActive {
		return nil, domain.ErrAccountInactive
	}
	return u, nil
}
