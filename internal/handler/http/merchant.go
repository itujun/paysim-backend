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

// MerchantSettingsService: pengaturan merchant dari dashboard (usecase webhook).
type MerchantSettingsService interface {
	RotateSecret(ctx context.Context, merchantUserID uuid.UUID) (string, error)
}

type MerchantHandler struct {
	svc MerchantSettingsService
}

func NewMerchantHandler(svc MerchantSettingsService) *MerchantHandler {
	return &MerchantHandler{svc: svc}
}

type webhookSecretResponse struct {
	WebhookSecret string `json:"webhook_secret"`
}

// RotateWebhookSecret godoc: POST /api/merchant/webhook-secret/rotate — secret baru, tampil sekali.
func (h *MerchantHandler) RotateWebhookSecret(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("MerchantHandler.RotateWebhookSecret dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	secret, err := h.svc.RotateSecret(c.Request.Context(), p.UserID)
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
		return
	case response.ContextError(c, err):
		return
	default:
		_ = c.Error(err)
		response.InternalError(c)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, webhookSecretResponse{WebhookSecret: secret})
}
