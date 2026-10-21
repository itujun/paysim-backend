package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

// MerchantSettingsService: pengaturan merchant dari dashboard (usecase merchant).
type MerchantSettingsService interface {
	RotateSecret(ctx context.Context, merchantUserID uuid.UUID) (string, error)
	RotateAPIKey(ctx context.Context, merchantUserID uuid.UUID) (string, error)
	UpdateCallbackURL(ctx context.Context, merchantUserID uuid.UUID, url string) (string, error)
}

type MerchantHandler struct {
	svc MerchantSettingsService
}

func NewMerchantHandler(svc MerchantSettingsService) *MerchantHandler {
	return &MerchantHandler{svc: svc}
}

// merchantPrincipal: principal dari middleware.Auth (salah wiring → 500).
func merchantPrincipal(c *gin.Context, handler string) (middleware.Principal, bool) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New(handler + " dipasang tanpa middleware.Auth"))
		response.InternalError(c)
	}
	return p, ok
}

// writeMerchantSettingsError: pemetaan error bersama pengaturan merchant. Mengembalikan false
// bila err nil (pemanggil lanjut menulis respons sukses).
func writeMerchantSettingsError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case writeValidationError(c, err):
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
	return true
}

type webhookSecretResponse struct {
	WebhookSecret string `json:"webhook_secret"`
}

// RotateWebhookSecret godoc: POST /api/merchant/webhook-secret/rotate — secret baru, tampil sekali.
//
//	@Summary		Rotasi secret webhook
//	@Description	Secret baru tampil sekali; secret lama langsung tidak berlaku.
//	@Tags			Merchant
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	response.DataEnvelope{data=webhookSecretResponse}
//	@Failure		401	{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403	{object}	response.ErrorEnvelope	"FORBIDDEN (role) / ACCOUNT_INACTIVE"
//	@Failure		429	{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429	{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/merchant/webhook-secret/rotate [post]
func (h *MerchantHandler) RotateWebhookSecret(c *gin.Context) {
	p, ok := merchantPrincipal(c, "MerchantHandler.RotateWebhookSecret")
	if !ok {
		return
	}
	secret, err := h.svc.RotateSecret(c.Request.Context(), p.UserID)
	if writeMerchantSettingsError(c, err) {
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, webhookSecretResponse{WebhookSecret: secret})
}

type apiKeyResponse struct {
	APIKey string `json:"api_key"`
}

// RotateAPIKey godoc: POST /api/merchant/api-key/rotate — API key baru, tampil sekali; key lama
// langsung ditolak Payment API. Hanya lewat dashboard (JWT), bukan API key.
//
//	@Summary		Rotasi API key
//	@Description	Key baru tampil sekali; key lama langsung 401. Hanya lewat dashboard (JWT), bukan API key.
//	@Tags			Merchant
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	response.DataEnvelope{data=apiKeyResponse}
//	@Failure		401	{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403	{object}	response.ErrorEnvelope	"FORBIDDEN (role) / ACCOUNT_INACTIVE"
//	@Failure		429	{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429	{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500	{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/merchant/api-key/rotate [post]
func (h *MerchantHandler) RotateAPIKey(c *gin.Context) {
	p, ok := merchantPrincipal(c, "MerchantHandler.RotateAPIKey")
	if !ok {
		return
	}
	key, err := h.svc.RotateAPIKey(c.Request.Context(), p.UserID)
	if writeMerchantSettingsError(c, err) {
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, apiKeyResponse{APIKey: key})
}

type callbackURLRequest struct {
	CallbackURL string `json:"callback_url"`
}

type callbackURLResponse struct {
	CallbackURL string `json:"callback_url"`
}

// UpdateCallbackURL godoc: PATCH /api/merchant/callback-url { callback_url } — callback default
// untuk invoice baru (invoice & webhook yang sudah ada tidak berubah).
//
//	@Summary		Ubah callback URL default
//	@Description	Berlaku untuk invoice BARU; invoice & event webhook yang sudah ada menyimpan URL-nya sendiri.
//	@Tags			Merchant
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		callbackURLRequest	true	"URL http(s) absolut"
//	@Success		200		{object}	response.DataEnvelope{data=callbackURLResponse}
//	@Failure		400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401		{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403		{object}	response.ErrorEnvelope	"FORBIDDEN (role) / ACCOUNT_INACTIVE"
//	@Failure		429		{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429		{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/merchant/callback-url [patch]
func (h *MerchantHandler) UpdateCallbackURL(c *gin.Context) {
	p, ok := merchantPrincipal(c, "MerchantHandler.UpdateCallbackURL")
	if !ok {
		return
	}
	var req callbackURLRequest
	if !bindJSON(c, &req) {
		return
	}
	url, err := h.svc.UpdateCallbackURL(c.Request.Context(), p.UserID, req.CallbackURL)
	if writeMerchantSettingsError(c, err) {
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, callbackURLResponse{CallbackURL: url})
}
