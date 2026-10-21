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
	List(ctx context.Context, merchantUserID uuid.UUID, in refund.QueryInput) (refund.ListResult, error)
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
//
//	@Summary		Refund penuh (Payment API)
//	@Description	Sinkron. 201 untuk setiap refund yang TERCATAT, termasuk `status: failed` (lihat `failure_code`). Prasyarat gagal → 4xx tanpa refund. Invoice merchant lain = 404.
//	@Tags			Payment API
//	@Accept			json
//	@Produce		json
//	@Security		MerchantAPIKey
//	@Param			Idempotency-Key	header		string				true	"UUID unik per aksi; pakai ulang saat retry"
//	@Param			id				path		string				true	"ID payment request (UUID)"	format(uuid)
//	@Param			body			body		createRefundRequest	false	"Alasan (opsional)"
//	@Success		201				{object}	response.DataEnvelope{data=refundResponse}
//	@Header			201				{string}	Idempotent-Replayed		"true bila response diputar ulang dari key yang sama"
//	@Failure		400				{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401				{object}	response.ErrorEnvelope	"UNAUTHORIZED: API key tidak valid"
//	@Failure		403				{object}	response.ErrorEnvelope	"ACCOUNT_INACTIVE"
//	@Failure		404				{object}	response.ErrorEnvelope	"PAYMENT_NOT_FOUND"
//	@Failure		409				{object}	response.ErrorEnvelope	"PAYMENT_ALREADY_REFUNDED / IDEMPOTENCY_IN_PROGRESS"
//	@Failure		422				{object}	response.ErrorEnvelope	"PAYMENT_NOT_REFUNDABLE / IDEMPOTENCY_KEY_REUSED"
//	@Failure		429				{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429				{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		503				{object}	response.ErrorEnvelope	"SERVICE_UNAVAILABLE (server sibuk / store idempotency mati)"
//	@Header			503				{integer}	Retry-After				"Detik"
//	@Failure		500				{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/payments/{id}/refund [post]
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
	response.Data(c, http.StatusCreated, toRefundResponse(f))
}

// CreateFromDashboard: pintu dashboard (JWT merchant) untuk Create (lihat PaymentHandler.CreateFromDashboard).
//
//	@Summary		Refund penuh (dashboard)
//	@Description	Sama dengan `POST /payments/{id}/refund`, diautentikasi JWT merchant.
//	@Tags			Merchant
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			Idempotency-Key	header		string				true	"UUID unik per aksi; pakai ulang saat retry"
//	@Param			id				path		string				true	"ID payment request (UUID)"	format(uuid)
//	@Param			body			body		createRefundRequest	false	"Alasan (opsional)"
//	@Success		201				{object}	response.DataEnvelope{data=refundResponse}
//	@Header			201				{string}	Idempotent-Replayed		"true bila response diputar ulang dari key yang sama"
//	@Failure		400				{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401				{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403				{object}	response.ErrorEnvelope	"FORBIDDEN (role) / ACCOUNT_INACTIVE"
//	@Failure		404				{object}	response.ErrorEnvelope	"PAYMENT_NOT_FOUND"
//	@Failure		409				{object}	response.ErrorEnvelope	"PAYMENT_ALREADY_REFUNDED / IDEMPOTENCY_IN_PROGRESS"
//	@Failure		422				{object}	response.ErrorEnvelope	"PAYMENT_NOT_REFUNDABLE / IDEMPOTENCY_KEY_REUSED"
//	@Failure		429				{object}	response.ErrorEnvelope	"RATE_LIMITED"
//	@Header			429				{integer}	Retry-After				"Detik sampai jatah pulih"
//	@Failure		503				{object}	response.ErrorEnvelope	"SERVICE_UNAVAILABLE (server sibuk / store idempotency mati)"
//	@Header			503				{integer}	Retry-After				"Detik"
//	@Failure		500				{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/merchant/payments/{id}/refund [post]
func (h *RefundHandler) CreateFromDashboard(c *gin.Context) {
	h.Create(c)
}

func toRefundResponse(f domain.Refund) refundResponse {
	return refundResponse{
		RefundID: f.ID, PaymentID: f.PaymentRequestID, Amount: f.Amount, Currency: currencyIDR, Status: f.Status,
		FailureCode: f.FailureCode, Reason: f.Reason, ReferenceID: f.ReferenceID, ProcessedAt: f.ProcessedAt.UTC(),
	}
}

// refundListItemResponse: item riwayat refund — refund + konteks tampilan.
type refundListItemResponse struct {
	refundResponse
	MerchantID         uuid.UUID `json:"merchant_id"`
	MerchantName       string    `json:"merchant_name"`
	PaymentDescription *string   `json:"payment_description"`
}

// writeRefundList: respons daftar refund (merchant & admin) — bentuk sama.
func writeRefundList(c *gin.Context, res refund.ListResult) {
	items := make([]refundListItemResponse, len(res.Items))
	for i, x := range res.Items {
		items[i] = refundListItemResponse{
			refundResponse: toRefundResponse(x.Refund), MerchantID: x.MerchantID,
			MerchantName: x.MerchantName, PaymentDescription: x.PaymentDescription,
		}
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, listMeta(res.NextCursor))
}

// List godoc: GET /api/merchant/refunds?status=&limit=&cursor= — riwayat refund merchant
// pemanggil (US5.4), termasuk yang gagal, terbaru dulu.
//
//	@Summary		Riwayat refund merchant
//	@Description	Termasuk refund gagal, terbaru dulu.
//	@Tags			Merchant
//	@Produce		json
//	@Security		BearerAuth
//	@Param			status	query		string	false	"Filter status"	Enums(succeeded, failed)
//	@Param			limit	query		int		false	"1–100, default 20"
//	@Param			cursor	query		string	false	"next_cursor halaman sebelumnya (opaque)"
//	@Success		200		{object}	response.DataEnvelope{data=[]refundListItemResponse,meta=cursorMeta}
//	@Failure		400		{object}	response.ErrorEnvelope	"VALIDATION_ERROR / BAD_REQUEST"
//	@Failure		401		{object}	response.ErrorEnvelope	"UNAUTHORIZED / ACCESS_TOKEN_EXPIRED"
//	@Failure		403		{object}	response.ErrorEnvelope	"FORBIDDEN: role tidak diizinkan"
//	@Failure		500		{object}	response.ErrorEnvelope	"INTERNAL_ERROR"
//	@Router			/merchant/refunds [get]
func (h *RefundHandler) List(c *gin.Context) {
	p, ok := merchantPrincipal(c, "RefundHandler.List")
	if !ok {
		return
	}
	limit, ok := parseLimit(c)
	if !ok {
		return
	}
	res, err := h.svc.List(c.Request.Context(), p.UserID, refund.QueryInput{
		Status: c.Query("status"), Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		writeRefundError(c, err)
		return
	}
	writeRefundList(c, res)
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
