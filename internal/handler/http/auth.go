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
}

type AuthHandler struct{ svc AuthService }

func NewAuthHandler(svc AuthService) *AuthHandler { return &AuthHandler{svc: svc} }

// ---- DTO request/response ----

type registerUserRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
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
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
