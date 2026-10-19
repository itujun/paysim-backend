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
	"github.com/itujun/paysim-backend/internal/usecase/refund"
)

type RefundService interface {
	Create(ctx context.Context, in refund.CreateInput) (domain.Refund, error)
}

type RefundHandler struct {
	svc RefundService
}

func NewRefundHandler(svc RefundService) *RefundHandler {
	return &RefundHandler{svc: svc}
}

type createRefundRequest struct {
	Reason string `json:"reason"` // opsional
}

type refundResponse struct {
	RefundID    uuid.UUID                 `json:"refund_id"`
	PaymentID   uuid.UUID                 `json:"payment_id"`
	Amount      domain.Money              `json:"amount"`
	Currency    string                    `json:"currency"`
	Status      domain.RefundStatus       `json:"status"` // succeeded | failed (refund sinkron)
	FailureCode *domain.RefundFailureCode `json:"failure_code"`
	Reason      *string                   `json:"reason"`
	ReferenceID uuid.UUID                 `json:"reference_id"`
	ProcessedAt time.Time                 `json:"processed_at"`
}

// Create godoc: POST /api/payments/:id/refund (API key) & POST /api/merchant/payments/:id/refund
// (JWT merchant) — refund penuh sinkron. 201 untuk refund yang TERCATAT, termasuk status failed
// (eksekusi gagal: failure_code); prasyarat gagal → 4xx tanpa refund. Idempotency-Key wajib.
func (h *RefundHandler) Create(c *gin.Context) {
	p, id, ok := principalAndPaymentID(c, "Refund")
	if !ok {
		return
	}
	ref, ok := middleware.IdempotencyReference(c)
	if !ok {
		_ = c.Error(errors.New("RefundHandler.Create dipasang tanpa middleware.Idempotency"))
		response.InternalError(c)
		return
	}
	var req createRefundRequest
	if c.Request.ContentLength != 0 && !bindJSON(c, &req) { // body opsional
		return
	}
	f, err := h.svc.Create(c.Request.Context(), refund.CreateInput{
		MerchantUserID: p.UserID, PaymentID: id, Reason: req.Reason, ReferenceID: ref,
	})
	if err != nil {
		writeRefundError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, refundResponse{
		RefundID: f.ID, PaymentID: f.PaymentRequestID, Amount: f.Amount, Currency: currencyIDR, Status: f.Status,
		FailureCode: f.FailureCode, Reason: f.Reason, ReferenceID: f.ReferenceID, ProcessedAt: f.ProcessedAt.UTC(),
	})
}

// writeRefundError: ErrMerchantMissing & error tak dikenal → 500.
func writeRefundError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, refund.ErrPaymentNotFound):
		response.Error(c, http.StatusNotFound, response.CodePaymentNotFound, "Payment request tidak ditemukan")
	case errors.Is(err, domain.ErrPaymentAlreadyRefunded):
		response.Error(c, http.StatusConflict, response.CodePaymentAlreadyRefunded, "Payment request sudah di-refund")
	case errors.Is(err, domain.ErrPaymentNotRefundable):
		response.Error(c, http.StatusUnprocessableEntity, response.CodePaymentNotRefundable, "Hanya payment berstatus paid yang bisa di-refund")
	case errors.Is(err, domain.ErrIdempotencyKeyReused):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeIdempotencyKeyReused,
			"Idempotency-Key sudah dipakai untuk request dengan isi berbeda")
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
