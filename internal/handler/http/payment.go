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
	"github.com/itujun/paysim-backend/internal/usecase/payment"
)

// PaymentService adalah kontrak usecase payment request yang dibutuhkan handler.
type PaymentService interface {
	Create(ctx context.Context, in payment.CreateInput) (domain.PaymentRequest, error)
}

type PaymentHandler struct {
	svc PaymentService
	// publicURL: origin frontend (PUBLIC_APP_URL, tanpa "/" akhir); kosong = checkout_url null.
	publicURL string
}

func NewPaymentHandler(svc PaymentService, publicURL string) *PaymentHandler {
	return &PaymentHandler{svc: svc, publicURL: publicURL}
}

// createPaymentRequest hanya memeriksa BENTUK (amount string desimal, expires_in integer);
// aturan isi di usecase. Merchant selalu dari Principal (API key / JWT), tidak dari body.
type createPaymentRequest struct {
	Amount      domain.Money `json:"amount"`
	Description string       `json:"description"`
	CallbackURL string       `json:"callback_url"` // kosong = callback default merchant
	ExpiresIn   *int64       `json:"expires_in"`   // detik; tidak dikirim = 24 jam
}

type paymentResponse struct {
	PaymentID   uuid.UUID            `json:"payment_id"`
	MerchantID  uuid.UUID            `json:"merchant_id"`
	Amount      domain.Money         `json:"amount"`
	Currency    string               `json:"currency"`
	Description *string              `json:"description"`
	CallbackURL string               `json:"callback_url"`
	Status      domain.PaymentStatus `json:"status"`
	ExpiresAt   time.Time            `json:"expires_at"`
	CreatedAt   time.Time            `json:"created_at"`
	// CheckoutURL: halaman bayar untuk dibagikan ke pelanggan (frontend /pay/{id}).
	CheckoutURL *string `json:"checkout_url"`
}

// Create godoc: POST /api/payments (API key) & POST /api/merchant/payments (JWT) — satu
// handler, satu usecase; Idempotency-Key wajib (middleware.Idempotency).
func (h *PaymentHandler) Create(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("PaymentHandler.Create dipasang tanpa middleware autentikasi"))
		response.InternalError(c)
		return
	}
	var req createPaymentRequest
	if !bindJSON(c, &req) {
		return
	}
	pr, err := h.svc.Create(c.Request.Context(), payment.CreateInput{
		MerchantUserID: p.UserID, Amount: req.Amount, Description: req.Description,
		CallbackURL: req.CallbackURL, ExpiresIn: req.ExpiresIn,
	})
	if err != nil {
		writePaymentError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, h.toResponse(pr))
}

func (h *PaymentHandler) toResponse(p domain.PaymentRequest) paymentResponse {
	var checkout *string
	if h.publicURL != "" {
		checkout = new(h.publicURL + "/pay/" + p.ID.String())
	}
	return paymentResponse{
		PaymentID: p.ID, MerchantID: p.MerchantID, Amount: p.Amount, Currency: currencyIDR,
		Description: p.Description, CallbackURL: p.CallbackURL, Status: p.Status,
		ExpiresAt: p.ExpiresAt.UTC(), CreatedAt: p.CreatedAt.UTC(), CheckoutURL: checkout,
	}
}

// writePaymentError: payment.ErrMerchantMissing & error tak dikenal → 500 (dicatat ERROR).
func writePaymentError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}
