package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
)

// AuthService adalah kontrak usecase yang dibutuhkan handler (fake-able di test).
type AuthService interface {
	RegisterUser(ctx context.Context, in auth.RegisterUserInput) (*domain.User, error)
	RegisterMerchant(ctx context.Context, in auth.RegisterMerchantInput) (*auth.RegisterMerchantResult, error)
	Login(ctx context.Context, in auth.LoginInput) (*auth.LoginResult, error)
}

// CookieConfig mengatur atribut cookie refresh token yang bergantung environment.
type CookieConfig struct {
	Secure bool // true = cookie hanya dikirim lewat HTTPS (semua env kecuali development)
}

type AuthHandler struct {
	svc    AuthService
	cookie CookieConfig
}

func NewAuthHandler(svc AuthService, cookie CookieConfig) *AuthHandler {
	return &AuthHandler{svc: svc, cookie: cookie}
}

// Cookie refresh token:
//   - HttpOnly: tidak bisa dibaca JavaScript → aman dari pencurian via XSS.
//   - SameSite=Strict: tidak ikut terkirim dari situs lain → menutup CSRF.
//   - Path=/api/auth: hanya terkirim ke endpoint auth (refresh/logout), tidak ke setiap request API.
const (
	refreshCookieName = "paysim_refresh"
	refreshCookiePath = "/api/auth"
)

// ---- DTO request/response ----

type registerUserRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// loginResponse mengikuti bentuk respons OAuth2 (token_type, expires_in) agar familiar bagi client.
// Refresh token TIDAK ada di body — hanya di cookie httpOnly.
type loginResponse struct {
	AccessToken string       `json:"access_token"`
	TokenType   string       `json:"token_type"`
	ExpiresIn   int          `json:"expires_in"` // detik
	ExpiresAt   time.Time    `json:"expires_at"`
	User        userResponse `json:"user"`
}

type registerMerchantRequest struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	BusinessName string `json:"business_name"`
	CallbackURL  string `json:"callback_url"`
}

// userResponse sengaja tidak memuat PasswordHash: DTO terpisah dari entitas domain
// agar field sensitif tidak pernah ikut ter-serialize.
type userResponse struct {
	ID        uuid.UUID   `json:"id"`
	Email     string      `json:"email"`
	Role      domain.Role `json:"role"`
	CreatedAt time.Time   `json:"created_at"`
}

type merchantResponse struct {
	ID           uuid.UUID `json:"id"`
	BusinessName string    `json:"business_name"`
	CallbackURL  string    `json:"callback_url"`
	Balance      string    `json:"balance"` // string desimal ("0.00"), bukan number JSON — hindari float di client
}

type registerMerchantResponse struct {
	User     userResponse     `json:"user"`
	Merchant merchantResponse `json:"merchant"`
	APIKey   string           `json:"api_key"`
}

func toUserResponse(u *domain.User) userResponse {
	// UTC agar output konsisten terlepas dari zona waktu server/koneksi DB.
	return userResponse{ID: u.ID, Email: u.Email, Role: u.Role, CreatedAt: u.CreatedAt.UTC()}
}

// ---- Handler ----

// RegisterUser godoc: POST /api/auth/register
func (h *AuthHandler) RegisterUser(c *gin.Context) {
	var req registerUserRequest
	if !bindJSON(c, &req) {
		return
	}
	u, err := h.svc.RegisterUser(c.Request.Context(), auth.RegisterUserInput{Email: req.Email, Password: req.Password})
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toUserResponse(u))
}

// RegisterMerchant godoc: POST /api/auth/register/merchant
func (h *AuthHandler) RegisterMerchant(c *gin.Context) {
	var req registerMerchantRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.RegisterMerchant(c.Request.Context(), auth.RegisterMerchantInput{
		Email:        req.Email,
		Password:     req.Password,
		BusinessName: req.BusinessName,
		CallbackURL:  req.CallbackURL,
	})
	if err != nil {
		writeAuthError(c, err)
		return
	}
	// API key plaintext hanya muncul sekali di sini — jangan sampai di-cache proxy/browser.
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, registerMerchantResponse{
		User: toUserResponse(res.User),
		Merchant: merchantResponse{
			ID:           res.Merchant.ID,
			BusinessName: res.Merchant.BusinessName,
			CallbackURL:  res.Merchant.CallbackURL,
			Balance:      res.Merchant.Balance.String(),
		},
		APIKey: res.APIKey,
	})
}

// Login godoc: POST /api/auth/login
func (h *AuthHandler) Login(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, &req) {
		return
	}
	res, err := h.svc.Login(c.Request.Context(), auth.LoginInput{Email: req.Email, Password: req.Password})
	if err != nil {
		writeAuthError(c, err)
		return
	}

	h.setRefreshCookie(c, res.RefreshToken, res.RefreshExpiresAt)
	c.Header("Cache-Control", "no-store") // response berisi token
	c.JSON(http.StatusOK, loginResponse{
		AccessToken: res.AccessToken,
		TokenType:   "Bearer",
		ExpiresIn:   int(time.Until(res.AccessExpiresAt).Round(time.Second).Seconds()),
		ExpiresAt:   res.AccessExpiresAt.UTC(),
		User:        toUserResponse(res.User),
	})
}

func (h *AuthHandler) setRefreshCookie(c *gin.Context, token string, expiresAt time.Time) {
	//nolint:gosec // G124: Secure sengaja dinamis (false hanya di APP_ENV=development, tanpa TLS); HttpOnly & SameSite selalu aman
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     refreshCookiePath,
		Expires:  expiresAt.UTC(),
		MaxAge:   int(time.Until(expiresAt).Seconds()),
		HttpOnly: true,
		Secure:   h.cookie.Secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// writeAuthError memetakan error usecase/domain ke HTTP. Error context (client batal /
// antrean hashing lewat deadline) → 499/503, bukan 500. Error tak dikenal → 500,
// detailnya dicatat ke log (via c.Error) tapi tidak dibocorkan ke client.
func writeAuthError(c *gin.Context, err error) {
	var ve *auth.ValidationError
	switch {
	case errors.As(err, &ve):
		response.Error(c, http.StatusBadRequest, response.CodeValidation, ve.Error())
	case errors.Is(err, domain.ErrEmailAlreadyExists):
		response.Error(c, http.StatusConflict, response.CodeEmailAlreadyExists, "Email sudah terdaftar")
	case errors.Is(err, auth.ErrInvalidCredentials):
		response.Error(c, http.StatusUnauthorized, response.CodeInvalidCredentials, "Email atau password salah")
	case errors.Is(err, auth.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
