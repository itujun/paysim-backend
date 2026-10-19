// Package webhooksecret membuat secret HMAC webhook merchant — satu format untuk register
// merchant (usecase auth) dan rotasi (usecase webhook).
package webhooksecret

import (
	"errors"
	"fmt"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// New: secret baru (whsec_ + 32 byte acak base64url) beserta bentuk terenkripsinya.
func New(c domain.SecretCipher) (plain string, enc []byte, err error) {
	if c == nil { // salah wiring: jangan pernah menyimpan merchant tanpa secret diam-diam
		return "", nil, errors.New("webhooksecret: SecretCipher tidak dipasang")
	}
	plain = randtoken.New(domain.WebhookSecretPrefix)
	if enc, err = c.Seal([]byte(plain)); err != nil {
		return "", nil, fmt.Errorf("webhooksecret: enkripsi: %w", err)
	}
	return plain, enc, nil
}
