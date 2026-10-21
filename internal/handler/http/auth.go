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
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
)

// AuthService adalah kontrak usecase yang dibutuhkan handler (fake-able di test).
type AuthService interface {
	RegisterUser(ctx context.Context, in auth.RegisterUserInput) (*domain.User, error)
	RegisterMerchant(ctx context.Context, in auth.RegisterMerchantInput) (*auth.RegisterMerchantResult, error)
	Login(ctx context.Context, in auth.LoginInput) (*auth.Session, error)
	Refresh(ctx context.Context, refreshToken string) (*auth.Session, error)
	CurrentUser(ctx context.Context, userID uuid.UUID) (*domain.User, error)
	Logout(ctx context.Context, refreshToken string) error
	LogoutAll(ctx context.Context, userID uuid.UUID) error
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

// sessionResponse (login & refresh) mengikuti bentuk respons OAuth2 (token_type, expires_in)
// agar familiar bagi client. Refresh token TIDAK ada di body — hanya di cookie httpOnly.
type sessionResponse struct {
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
	ID           uuid.UUID    `json:"id"`
	BusinessName string       `json:"business_name"`
	CallbackURL  string       `json:"callback_url"`
	Balance      domain.Money `json:"balance"` // ter-serialize sebagai string desimal ("0.00")
}

type registerMerchantResponse struct {
	User     userResponse     `json:"user"`
	Merchant merchantResponse `json:"merchant"`
	APIKey   string           `json:"api_key"`
	// WebhookSecret: kunci HMAC verifikasi webhook PaySim (header PaySim-Signature). Sekali tampil.
	WebhookSecret string `json:"webhook_secret"`
}

func toUserResponse(u *domain.User) userResponse {
	// UTC agar output konsisten terlepas dari zona waktu server/koneksi DB.
	return userResponse{ID: u.ID, Email: u.Email, Role: u.Role, CreatedAt: u.CreatedAt.UTC()}
}

// ---- Handler ----

// RegisterUser godoc: POST /api/auth/register
//
//	@Summary	Registrasi user (wallet dibuat otomatis)
//	@Tags		Auth
//	@Accept		json
//	@Produce	json
//	@Param		body	body		registerUserRequest	true	"Password 8–128 karakter, minimal satu huruf & satu angka"
//	@Success	201		{object}	userResponse
//	@Failure	400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure	409		{object}	response.ErrorEnvelope	"EMAIL_ALREADY_EXISTS"
//	@Failure	429		{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header		429		{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure	500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router		/auth/register [post]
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
//
//	@Summary		Registrasi merchant
//	@Description	`api_key` & `webhook_secret` hanya tampil SEKALI di response ini (`Cache-Control: no-store`).
//	@Tags			Auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		registerMerchantRequest	true	"Data merchant"
//	@Success		201		{object}	registerMerchantResponse
//	@Failure		400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		409		{object}	response.ErrorEnvelope	"EMAIL_ALREADY_EXISTS"
//	@Failure		429		{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429		{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/auth/register/merchant [post]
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
	// API key & webhook secret plaintext hanya muncul sekali di sini — jangan sampai di-cache proxy/browser.
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, registerMerchantResponse{
		User: toUserResponse(res.User),
		Merchant: merchantResponse{
			ID:           res.Merchant.ID,
			BusinessName: res.Merchant.BusinessName,
			CallbackURL:  res.Merchant.CallbackURL,
			Balance:      res.Merchant.Balance,
		},
		APIKey:        res.APIKey,
		WebhookSecret: res.WebhookSecret,
	})
}

// Login godoc: POST /api/auth/login
//
//	@Summary		Login
//	@Description	Access token di body; refresh token di cookie httpOnly `paysim_refresh`. Rate limit per IP dan per email (hanya percobaan gagal).
//	@Tags			Auth
//	@Accept			json
//	@Produce		json
//	@Param			body	body		loginRequest	true	"Kredensial"
//	@Success		200		{object}	sessionResponse
//	@Failure		400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401		{object}	response.ErrorEnvelope	"INVALID_CREDENTIALS"
//	@Failure		403		{object}	response.ErrorEnvelope	"ACCOUNT_INACTIVE"
//	@Failure		429		{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429		{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		503		{object}	response.ErrorEnvelope	"SERVICE_UNAVAILABLE (server sibuk / store idempotency mati)"
//	@Header			503		{integer}	Retry-After				"Detik"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/auth/login [post]
func (h *AuthHandler) Login(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, &req) {
		return
	}
	s, err := h.svc.Login(c.Request.Context(), auth.LoginInput{Email: req.Email, Password: req.Password})
	if err != nil {
		writeAuthError(c, err)
		return
	}
	h.writeSession(c, s)
}

// Refresh godoc: POST /api/auth/refresh — refresh token dibaca dari cookie, bukan body.
//
//	@Summary		Rotasi refresh token
//	@Description	Membaca cookie `paysim_refresh` dan menggantinya. Token lama yang dipakai ulang mencabut seluruh sesi (family). Jangan dipanggil serentak dari beberapa tab.
//	@Tags			Auth
//	@Produce		json
//	@Success		200	{object}	sessionResponse
//	@Failure		401	{object}	response.ErrorEnvelope	"TOKEN_INVALID / TOKEN_EXPIRED / TOKEN_REUSED"
//	@Failure		403	{object}	response.ErrorEnvelope	"ACCOUNT_INACTIVE"
//	@Failure		429	{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429	{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/auth/refresh [post]
func (h *AuthHandler) Refresh(c *gin.Context) {
	token, _ := c.Cookie(refreshCookieName) // cookie tidak ada → "" → ditolak usecase
	s, err := h.svc.Refresh(c.Request.Context(), token)
	if err != nil {
		// Sesi sudah mati: hapus cookie agar browser berhenti mengirim token yang tidak berguna.
		if isSessionDead(err) {
			h.clearRefreshCookie(c)
		}
		writeAuthError(c, err)
		return
	}
	h.writeSession(c, s)
}

// Me godoc: GET /api/auth/me — wajib di belakang middleware.Auth.
//
//	@Summary	Akun pemilik access token
//	@Tags		Auth
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	userResponse
//	@Failure	401	{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure	403	{object}	response.ErrorEnvelope	"ACCOUNT_INACTIVE"
//	@Failure	500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router		/auth/me [get]
func (h *AuthHandler) Me(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("AuthHandler.Me dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	u, err := h.svc.CurrentUser(c.Request.Context(), p.UserID)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(u))
}

// Logout godoc: POST /api/auth/logout — mencabut sesi perangkat ini.
// Sengaja TIDAK mewajibkan access token: pengguna dengan access token kedaluwarsa tetap
// harus bisa keluar. CSRF tertutup oleh cookie SameSite=Strict.
//
//	@Summary		Logout perangkat ini
//	@Description	Mencabut sesi dari cookie refresh; idempoten, tanpa access token.
//	@Tags			Auth
//	@Success		204
//	@Failure		429	{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429	{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/auth/logout [post]
func (h *AuthHandler) Logout(c *gin.Context) {
	token, _ := c.Cookie(refreshCookieName)
	if err := h.svc.Logout(c.Request.Context(), token); err != nil {
		// Cookie dipertahankan: sesi di server belum tercabut, klien harus bisa mengulang.
		writeAuthError(c, err)
		return
	}
	h.clearRefreshCookie(c)
	c.Status(http.StatusNoContent)
}

// LogoutAll godoc: POST /api/auth/logout-all — mencabut semua sesi user di semua perangkat.
// Wajib access token (di belakang middleware.Auth) karena berdampak ke perangkat lain.
//
//	@Summary		Logout semua perangkat
//	@Description	Access token yang sudah terbit tetap berlaku ≤ 15 menit.
//	@Tags			Auth
//	@Security		BearerAuth
//	@Success		204
//	@Failure		401	{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/auth/logout-all [post]
func (h *AuthHandler) LogoutAll(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("AuthHandler.LogoutAll dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	if err := h.svc.LogoutAll(c.Request.Context(), p.UserID); err != nil {
		writeAuthError(c, err)
		return
	}
	h.clearRefreshCookie(c)
	c.Status(http.StatusNoContent)
}

func isSessionDead(err error) bool {
	return errors.Is(err, auth.ErrRefreshTokenInvalid) ||
		errors.Is(err, domain.ErrRefreshTokenReused) ||
		errors.Is(err, domain.ErrRefreshTokenExpired) ||
		errors.Is(err, domain.ErrAccountInactive)
}

// writeSession menulis response sukses login/refresh: cookie refresh + access token di body.
func (h *AuthHandler) writeSession(c *gin.Context, s *auth.Session) {
	h.setRefreshCookie(c, s.RefreshToken, s.RefreshExpiresAt)
	c.Header("Cache-Control", "no-store") // response berisi token
	c.JSON(http.StatusOK, sessionResponse{
		AccessToken: s.AccessToken,
		TokenType:   "Bearer",
		ExpiresIn:   int(time.Until(s.AccessExpiresAt).Round(time.Second).Seconds()),
		ExpiresAt:   s.AccessExpiresAt.UTC(),
		User:        toUserResponse(s.User),
	})
}

func (h *AuthHandler) setRefreshCookie(c *gin.Context, token string, expiresAt time.Time) {
	h.writeRefreshCookie(c, token, expiresAt.UTC(), int(time.Until(expiresAt).Seconds()))
}

// clearRefreshCookie: MaxAge < 0 → browser langsung menghapus cookie. Atribut Path wajib
// sama dengan saat dibuat, kalau tidak browser menganggapnya cookie lain.
func (h *AuthHandler) clearRefreshCookie(c *gin.Context) {
	h.writeRefreshCookie(c, "", time.Unix(0, 0).UTC(), -1)
}

func (h *AuthHandler) writeRefreshCookie(c *gin.Context, value string, expires time.Time, maxAge int) {
	//nolint:gosec // G124: Secure sengaja dinamis (false hanya di APP_ENV=development, tanpa TLS); HttpOnly & SameSite selalu aman
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     refreshCookieName,
		Value:    value,
		Path:     refreshCookiePath,
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cookie.Secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// writeAuthError memetakan error usecase/domain ke HTTP. Error context (client batal /
// antrean hashing lewat deadline) → 499/503, bukan 500. Error tak dikenal → 500,
// detailnya dicatat ke log (via c.Error) tapi tidak dibocorkan ke client.
func writeAuthError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, domain.ErrEmailAlreadyExists):
		response.Error(c, http.StatusConflict, response.CodeEmailAlreadyExists, "Email sudah terdaftar")
	case errors.Is(err, auth.ErrInvalidCredentials):
		response.Error(c, http.StatusUnauthorized, response.CodeInvalidCredentials, "Email atau password salah")
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case errors.Is(err, auth.ErrRefreshTokenInvalid):
		response.Error(c, http.StatusUnauthorized, response.CodeTokenInvalid, "Sesi tidak valid, silakan login")
	case errors.Is(err, domain.ErrRefreshTokenExpired):
		response.Error(c, http.StatusUnauthorized, response.CodeTokenExpired, "Sesi kedaluwarsa, silakan login ulang")
	case errors.Is(err, domain.ErrNotFound):
		// Token sah tapi akunnya sudah tidak ada — identitas di token tidak bisa dipakai lagi.
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "Akun tidak ditemukan, silakan login ulang")
	case errors.Is(err, domain.ErrRefreshTokenReused):
		response.Error(c, http.StatusUnauthorized, response.CodeTokenReused, "Sesi dicabut karena token dipakai ulang, silakan login ulang")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
