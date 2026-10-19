package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// APIKeyPrefix: semua API key merchant berawalan ini (psk_sb_ untuk sandbox). Token tanpa
// prefix ditolak tanpa query DB — termasuk access token JWT yang salah alamat.
const APIKeyPrefix = "psk_"

const apiKeyRealm = `Bearer realm="paysim-api"` //nolint:gosec // G101: nilai header WWW-Authenticate, bukan kredensial

// APIKeyAuth mengautentikasi Payment API server-to-server lewat "Authorization: Bearer <API key>"
// (pola Stripe). Key dicari lewat SHA-256-nya (index UNIQUE api_key_hash); hasilnya Principal
// merchant yang SAMA dengan jalur JWT dashboard, sehingga RequireRole, rate limit ByUser, dan
// Idempotency berlaku identik untuk kedua jalur.
//
// Status akun (users.is_active) tidak dicek di sini: usecase memeriksanya dari data merchant
// yang dibacanya sendiri, sama untuk API key maupun JWT.
func APIKeyAuth(merchants domain.MerchantReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		key, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", apiKeyRealm)
			response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "Header Authorization: Bearer <API key> wajib diisi")
			return
		}
		if !strings.HasPrefix(key, APIKeyPrefix) {
			rejectAPIKey(c)
			return
		}
		m, err := merchants.GetByAPIKeyHash(c.Request.Context(), randtoken.Hash(key))
		switch {
		case errors.Is(err, domain.ErrNotFound):
			rejectAPIKey(c)
			return
		case response.ContextError(c, err):
			return
		case err != nil:
			_ = c.Error(err)
			response.InternalError(c)
			return
		}
		c.Set(principalKey, Principal{UserID: m.UserID, Role: domain.RoleMerchant})
		c.Next()
	}
}

func rejectAPIKey(c *gin.Context) {
	c.Header("WWW-Authenticate", apiKeyRealm+`, error="invalid_token"`)
	response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "API key tidak valid")
}
