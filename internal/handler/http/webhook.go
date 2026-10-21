package http

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// TopupNotificationService adalah kontrak usecase yang dibutuhkan receiver webhook gateway.
type TopupNotificationService interface {
	HandleTopupNotification(ctx context.Context, body []byte) error
}

type WebhookHandler struct {
	svc TopupNotificationService
}

func NewWebhookHandler(svc TopupNotificationService) *WebhookHandler {
	return &WebhookHandler{svc: svc}
}

// webhookAckResponse: balasan 200 ke Midtrans (isi tidak dibaca Midtrans, hanya status HTTP).
type webhookAckResponse struct {
	Status string `json:"status" example:"ok"`
}

// maxNotificationBody: notifikasi Midtrans < 2 KiB; batas yang sama dengan body JSON lain.
const maxNotificationBody = maxJSONBody

// Midtrans godoc: POST /api/webhooks/midtrans — HTTP Notification Midtrans. Publik (tanpa
// access token): autentikasinya signature_key di payload, diverifikasi sebelum menyentuh DB.
//
// Midtrans mengulang notifikasi selama respons bukan 2xx. Karena itu 2xx dibalas untuk semua
// hasil yang tidak akan berubah bila diulang (sukses, duplikat, anomali yang dicatat ERROR),
// dan non-2xx hanya untuk kegagalan yang bisa pulih dengan retry (mis. DB putus) atau
// request yang memang bukan dari Midtrans.
//
//	@Summary		Notifikasi HTTP Midtrans
//	@Description	Diautentikasi `signature_key` (SHA512) di payload, bukan token. 2xx untuk semua hasil yang tidak berubah bila diulang (termasuk duplikat & anomali yang dicatat untuk rekonsiliasi).
//	@Tags			Webhooks
//	@Accept			json
//	@Produce		json
//	@Param			body	body		object	true	"Payload notifikasi Midtrans"
//	@Success		200		{object}	webhookAckResponse
//	@Failure		400		{object}	response.ErrorEnvelope	"BAD_REQUEST: payload tidak valid"
//	@Failure		401		{object}	response.ErrorEnvelope	"INVALID_SIGNATURE"
//	@Failure		404		{object}	response.ErrorEnvelope	"TOPUP_NOT_FOUND"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/webhooks/midtrans [post]
func (h *WebhookHandler) Midtrans(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxNotificationBody))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Body notifikasi tidak bisa dibaca (maks 64 KiB)")
		return
	}

	err = h.svc.HandleTopupNotification(c.Request.Context(), body)
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrInvalidSignature):
		_ = c.Error(err) // order_id di log: jejak percobaan pemalsuan
		response.Error(c, http.StatusUnauthorized, response.CodeInvalidSignature, "Signature notifikasi tidak valid")
		return
	case errors.Is(err, domain.ErrInvalidNotification):
		_ = c.Error(err)
		response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Payload notifikasi tidak valid")
		return
	case errors.Is(err, wallet.ErrTopupNotFound):
		response.Error(c, http.StatusNotFound, response.CodeTopupNotFound, "Top-up tidak ditemukan")
		return
	case errors.Is(err, domain.ErrTopupAmountMismatch),
		errors.Is(err, domain.ErrTopupStatusConflict),
		errors.Is(err, domain.ErrMoneyOverflow), // credit melewati MaxMoney: tx rollback, tetap pending
		errors.Is(err, wallet.ErrNotificationIgnored):
		// Diulang pun hasilnya sama → 200 agar Midtrans berhenti, tetapi dicatat ERROR
		// (middleware.Logger) untuk rekonsiliasi manual.
		_ = c.Error(err)
	case response.ContextError(c, err):
		return
	default:
		_ = c.Error(err)
		response.InternalError(c)
		return
	}
	c.JSON(http.StatusOK, webhookAckResponse{Status: "ok"})
}
