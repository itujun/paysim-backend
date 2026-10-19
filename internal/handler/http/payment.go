package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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
	GetCheckout(ctx context.Context, userID, paymentID uuid.UUID) (payment.CheckoutView, error)
	Checkout(ctx context.Context, in payment.CheckoutInput) (payment.CheckoutResult, error)
	MerchantProfile(ctx context.Context, merchantUserID uuid.UUID) (domain.Merchant, error)
	ListForMerchant(ctx context.Context, in payment.ListInput) (payment.ListResult, error)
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

// checkoutViewResponse: data halaman bayar untuk user — TANPA callback_url & merchant_id
// (detail integrasi merchant bukan urusan pembayar).
type checkoutViewResponse struct {
	PaymentID    uuid.UUID            `json:"payment_id"`
	MerchantName string               `json:"merchant_name"`
	Amount       domain.Money         `json:"amount"`
	Currency     string               `json:"currency"`
	Description  *string              `json:"description"`
	Status       domain.PaymentStatus `json:"status"` // efektif: pending lewat batas = expired
	ExpiresAt    time.Time            `json:"expires_at"`
	PaidAt       *time.Time           `json:"paid_at"`
	PaidByMe     bool                 `json:"paid_by_me"`
}

// GetCheckout godoc: GET /api/payments/:id — invoice untuk halaman checkout (role user).
func (h *PaymentHandler) GetCheckout(c *gin.Context) {
	p, id, ok := principalAndPaymentID(c, "GetCheckout")
	if !ok {
		return
	}
	v, err := h.svc.GetCheckout(c.Request.Context(), p.UserID, id)
	if err != nil {
		writePaymentError(c, err)
		return
	}
	var paidAt *time.Time
	if v.Payment.PaidAt != nil {
		paidAt = new(v.Payment.PaidAt.UTC())
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, checkoutViewResponse{
		PaymentID: v.Payment.ID, MerchantName: v.MerchantName, Amount: v.Payment.Amount, Currency: currencyIDR,
		Description: v.Payment.Description, Status: v.Payment.Status, ExpiresAt: v.Payment.ExpiresAt.UTC(),
		PaidAt: paidAt, PaidByMe: v.PaidByMe,
	})
}

type checkoutResponse struct {
	PaymentID    uuid.UUID            `json:"payment_id"`
	Status       domain.PaymentStatus `json:"status"`
	Amount       domain.Money         `json:"amount"`
	Currency     string               `json:"currency"`
	PaidAt       time.Time            `json:"paid_at"`
	ReferenceID  uuid.UUID            `json:"reference_id"`
	WalletID     uuid.UUID            `json:"wallet_id"`
	BalanceAfter domain.Money         `json:"balance_after"` // saldo wallet pembayar
}

// Checkout godoc: POST /api/payments/:id/pay — bayar invoice dengan saldo wallet (role user).
// Body tidak dipakai. Idempotency-Key wajib; invoice yang sudah dibayar user yang sama dijawab
// dengan hasil yang sama (201) walau key berbeda.
func (h *PaymentHandler) Checkout(c *gin.Context) {
	p, id, ok := principalAndPaymentID(c, "Checkout")
	if !ok {
		return
	}
	ref, ok := middleware.IdempotencyReference(c)
	if !ok {
		_ = c.Error(errors.New("PaymentHandler.Checkout dipasang tanpa middleware.Idempotency"))
		response.InternalError(c)
		return
	}
	res, err := h.svc.Checkout(c.Request.Context(), payment.CheckoutInput{UserID: p.UserID, PaymentID: id, ReferenceID: ref})
	if err != nil {
		writePaymentError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusCreated, checkoutResponse{
		PaymentID: res.Payment.ID, Status: res.Payment.Status, Amount: res.Payment.Amount, Currency: currencyIDR,
		PaidAt: res.Payment.PaidAt.UTC(), ReferenceID: res.ReferenceID, WalletID: res.WalletID,
		BalanceAfter: res.BalanceAfter,
	})
}

// principalAndPaymentID: identitas (middleware.Auth) + :id invoice (UUID, selain itu 400).
func principalAndPaymentID(c *gin.Context, handler string) (middleware.Principal, uuid.UUID, bool) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(fmt.Errorf("PaymentHandler.%s dipasang tanpa middleware.Auth", handler))
		response.InternalError(c)
		return middleware.Principal{}, uuid.Nil, false
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeValidation, "id: harus UUID")
		return middleware.Principal{}, uuid.Nil, false
	}
	return p, id, true
}

// writePaymentError: payment.ErrMerchantMissing/ErrWalletMissing & error tak dikenal → 500.
func writePaymentError(c *gin.Context, err error) {
	switch {
	case writeValidationError(c, err):
	case errors.Is(err, payment.ErrPaymentNotFound):
		response.Error(c, http.StatusNotFound, response.CodePaymentNotFound, "Payment request tidak ditemukan")
	case errors.Is(err, domain.ErrPaymentAlreadyPaid):
		response.Error(c, http.StatusConflict, response.CodePaymentAlreadyPaid, "Payment request sudah dibayar")
	case errors.Is(err, domain.ErrPaymentExpired):
		response.Error(c, http.StatusUnprocessableEntity, response.CodePaymentExpired, "Payment request sudah kedaluwarsa")
	case errors.Is(err, domain.ErrInsufficientBalance):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeInsufficientBalance, "Saldo tidak mencukupi")
	case errors.Is(err, domain.ErrMoneyOverflow):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeBalanceLimitExceeded, "Nominal melebihi batas maksimum saldo merchant")
	case errors.Is(err, domain.ErrMerchantInactive):
		response.Error(c, http.StatusUnprocessableEntity, response.CodeMerchantInactive, "Merchant sedang tidak dapat menerima pembayaran")
	case errors.Is(err, domain.ErrAccountInactive):
		response.Error(c, http.StatusForbidden, response.CodeAccountInactive, "Akun dinonaktifkan")
	case response.ContextError(c, err):
	default:
		_ = c.Error(err)
		response.InternalError(c)
	}
}

type merchantProfileResponse struct {
	MerchantID   uuid.UUID    `json:"merchant_id"`
	BusinessName string       `json:"business_name"`
	CallbackURL  string       `json:"callback_url"` // target webhook default
	Balance      domain.Money `json:"balance"`
	Currency     string       `json:"currency"`
	// WebhookSecretConfigured: false = merchant lama tanpa secret → webhook gagal sampai rotate.
	WebhookSecretConfigured bool      `json:"webhook_secret_configured"`
	UpdatedAt               time.Time `json:"updated_at"`
}

// MerchantProfile godoc: GET /api/merchant/profile — profil & saldo merchant (dashboard, JWT).
func (h *PaymentHandler) MerchantProfile(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("PaymentHandler.MerchantProfile dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	m, err := h.svc.MerchantProfile(c.Request.Context(), p.UserID)
	if err != nil {
		writePaymentError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Data(c, http.StatusOK, merchantProfileResponse{
		MerchantID: m.ID, BusinessName: m.BusinessName, CallbackURL: m.CallbackURL, Balance: m.Balance,
		Currency: currencyIDR, WebhookSecretConfigured: m.WebhookSecretEnc != nil, UpdatedAt: m.UpdatedAt.UTC(),
	})
}

type webhookSummaryResponse struct {
	EventType    domain.WebhookEventType `json:"event_type"`
	Status       domain.WebhookStatus    `json:"status"`
	AttemptCount int                     `json:"attempt_count"`
}

type merchantPaymentResponse struct {
	PaymentID   uuid.UUID               `json:"payment_id"`
	Amount      domain.Money            `json:"amount"`
	Currency    string                  `json:"currency"`
	Description *string                 `json:"description"`
	Status      domain.PaymentStatus    `json:"status"` // efektif
	CreatedAt   time.Time               `json:"created_at"`
	ExpiresAt   time.Time               `json:"expires_at"`
	PaidAt      *time.Time              `json:"paid_at"`
	CheckoutURL *string                 `json:"checkout_url"`
	Webhook     *webhookSummaryResponse `json:"webhook"` // event terakhir; null = belum ada
}

// ListMerchantPayments godoc: GET /api/merchant/payments?limit=&cursor= — invoice milik merchant,
// terbaru dulu (keyset). `{ data: [...], meta: { next_cursor } }`.
func (h *PaymentHandler) ListMerchantPayments(c *gin.Context) {
	p, ok := middleware.PrincipalFrom(c)
	if !ok {
		_ = c.Error(errors.New("PaymentHandler.ListMerchantPayments dipasang tanpa middleware.Auth"))
		response.InternalError(c)
		return
	}
	in := payment.ListInput{MerchantUserID: p.UserID, Cursor: c.Query("cursor")}
	if v, ok := c.GetQuery("limit"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			response.Error(c, http.StatusBadRequest, response.CodeValidation, "limit: harus bilangan bulat")
			return
		}
		in.Limit = &n
	}
	res, err := h.svc.ListForMerchant(c.Request.Context(), in)
	if err != nil {
		writePaymentError(c, err)
		return
	}
	items := make([]merchantPaymentResponse, len(res.Items)) // [] bukan null saat kosong
	for i, it := range res.Items {
		r := h.toResponse(it.PaymentRequest)
		items[i] = merchantPaymentResponse{
			PaymentID: it.ID, Amount: it.Amount, Currency: currencyIDR, Description: it.Description, Status: it.Status,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, CheckoutURL: r.CheckoutURL,
		}
		if it.PaidAt != nil {
			items[i].PaidAt = new(it.PaidAt.UTC())
		}
		if w := it.LastWebhook; w != nil {
			items[i].Webhook = &webhookSummaryResponse{EventType: w.EventType, Status: w.Status, AttemptCount: w.AttemptCount}
		}
	}
	var meta cursorMeta
	if res.NextCursor != "" {
		meta.NextCursor = &res.NextCursor
	}
	c.Header("Cache-Control", "no-store")
	response.List(c, http.StatusOK, items, meta)
}
