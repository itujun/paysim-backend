package middleware

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
)

// TokenVerifier memverifikasi access token (implementasi: accesstoken.Manager).
type TokenVerifier interface {
	Verify(token string) (accesstoken.Claims, error)
}

// Principal adalah identitas pemanggil yang sudah terautentikasi.
type Principal struct {
	UserID uuid.UUID
	Role   domain.Role
}

// principalKey tidak diekspor: hanya package ini yang bisa menulis principal ke context,
// sehingga handler tidak mungkin "memalsukan" identitas lewat c.Set dengan key yang sama.
const principalKey = "paysim.principal"

// Auth mewajibkan header "Authorization: Bearer <access token>" yang valid.
// Gagal → 401 + header WWW-Authenticate (RFC 6750) dengan kode yang bisa ditindaklanjuti client:
//   - ACCESS_TOKEN_EXPIRED → cukup panggil POST /api/auth/refresh lalu ulangi request.
//   - UNAUTHORIZED         → token tidak ada / palsu / rusak → login ulang.
//
// Hanya memverifikasi token (tanpa query DB) — itulah gunanya JWT stateless. Konsekuensinya,
// akun yang dinonaktifkan tetap lolos sampai access token-nya habis (maks. 15 menit).
func Auth(v TokenVerifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", `Bearer realm="paysim"`)
			response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "Header Authorization dengan skema Bearer wajib diisi")
			return
		}

		claims, err := v.Verify(token)
		if err != nil {
			c.Header("WWW-Authenticate", `Bearer realm="paysim", error="invalid_token"`)
			if errors.Is(err, accesstoken.ErrExpired) {
				response.Error(c, http.StatusUnauthorized, response.CodeAccessTokenExpired, "Access token kedaluwarsa, lakukan refresh")
				return
			}
			response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "Access token tidak valid")
			return
		}

		role := domain.Role(claims.Role)
		if !role.Valid() { // signature sah tapi role asing → tolak (fail closed)
			c.Header("WWW-Authenticate", `Bearer realm="paysim", error="invalid_token"`)
			response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "Access token tidak valid")
			return
		}

		c.Set(principalKey, Principal{UserID: claims.UserID, Role: role})
		c.Next()
	}
}

// RequireRole hanya meloloskan principal dengan salah satu role yang diizinkan; selain itu 403.
// Wajib dipasang SETELAH Auth. Daftar role kosong adalah bug konfigurasi → panic saat startup.
func RequireRole(roles ...domain.Role) gin.HandlerFunc {
	if len(roles) == 0 {
		panic("middleware.RequireRole: minimal satu role")
	}
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			// Route terlindungi tanpa Auth di depannya: bug wiring. Fail closed + catat di log.
			_ = c.Error(errors.New("middleware.RequireRole dipakai tanpa middleware.Auth"))
			response.InternalError(c)
			return
		}
		if !slices.Contains(roles, p.Role) {
			response.Error(c, http.StatusForbidden, response.CodeForbidden, "Role Anda tidak diizinkan mengakses resource ini")
			return
		}
		c.Next()
	}
}

// PrincipalFrom membaca identitas yang dipasang Auth. ok=false berarti route tidak melewati Auth.
func PrincipalFrom(c *gin.Context) (Principal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return Principal{}, false
	}
	p, ok := v.(Principal)
	return p, ok
}

// bearerToken mengambil token dari "Bearer <token>". Skema case-insensitive (RFC 7235);
// token tidak boleh kosong atau mengandung spasi.
func bearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t") {
		return "", false
	}
	return token, true
}
