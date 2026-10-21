// Package response menyeragamkan bentuk response HTTP, terutama format error tunggal:
// { "error": { "code": "KODE_ERROR", "message": "Pesan deskriptif" } }
package response

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	CodeBadRequest       = "BAD_REQUEST"
	CodeValidation       = "VALIDATION_ERROR"
	CodeUnauthorized     = "UNAUTHORIZED"
	CodeForbidden        = "FORBIDDEN"
	CodeNotFound         = "NOT_FOUND"
	CodeConflict         = "CONFLICT"
	CodeMethodNotAllowed = "METHOD_NOT_ALLOWED"
	CodeInternal         = "INTERNAL_ERROR"
	CodeUnavailable      = "SERVICE_UNAVAILABLE"
	CodeClientClosed     = "CLIENT_CLOSED_REQUEST"

	// 409 = konflik state; jenis konfliknya dibedakan lewat code. Celah enumerasi email lewat
	// kode ini dibatasi rate limit register (T4.2).
	CodeEmailAlreadyExists = "EMAIL_ALREADY_EXISTS"

	CodeInvalidCredentials = "INVALID_CREDENTIALS" //nolint:gosec // G101: kode error, bukan kredensial
	CodeAccountInactive    = "ACCOUNT_INACTIVE"
	CodeTokenInvalid       = "TOKEN_INVALID"
	CodeTokenExpired       = "TOKEN_EXPIRED"
	CodeTokenReused        = "TOKEN_REUSED"
	CodeAccessTokenExpired = "ACCESS_TOKEN_EXPIRED"

	// Wallet. Tujuan tidak ada & tujuan nonaktif sengaja satu kode (anti-enumerasi).
	CodeRecipientNotFound    = "RECIPIENT_NOT_FOUND"
	CodeSelfTransfer         = "SELF_TRANSFER"
	CodeInsufficientBalance  = "INSUFFICIENT_BALANCE"
	CodeBalanceLimitExceeded = "BALANCE_LIMIT_EXCEEDED"

	// Idempotency-Key: 409 = request dengan key sama masih diproses; 422 = key sama, payload beda.
	CodeIdempotencyInProgress = "IDEMPOTENCY_IN_PROGRESS"
	CodeIdempotencyKeyReused  = "IDEMPOTENCY_KEY_REUSED"

	// 429 + Retry-After: jatah rate limit habis (T4.2).
	CodeRateLimited = "RATE_LIMITED"

	// 502: server PaySim sehat, payment gateway hulu (Midtrans) yang gagal.
	CodePaymentGatewayError = "PAYMENT_GATEWAY_ERROR"

	// Webhook gateway.
	CodeInvalidSignature = "INVALID_SIGNATURE"
	CodeTopupNotFound    = "TOPUP_NOT_FOUND"

	// Payment request / checkout.
	CodePaymentNotFound    = "PAYMENT_NOT_FOUND"
	CodePaymentAlreadyPaid = "PAYMENT_ALREADY_PAID" // 409: konflik state invoice
	CodePaymentExpired     = "PAYMENT_EXPIRED"      // 422: aturan bisnis (lewat batas bayar)
	CodeMerchantInactive   = "MERCHANT_INACTIVE"

	// Refund.
	CodePaymentAlreadyRefunded = "PAYMENT_ALREADY_REFUNDED" // 409: konflik state invoice
	CodePaymentNotRefundable   = "PAYMENT_NOT_REFUNDABLE"   // 422: invoice belum dibayar

	// Admin.
	CodeUserNotFound          = "USER_NOT_FOUND"
	CodeAdminAccountProtected = "ADMIN_ACCOUNT_PROTECTED"
	CodeWebhookNotFound       = "WEBHOOK_NOT_FOUND"
	CodeWebhookNotRetryable   = "WEBHOOK_NOT_RETRYABLE" // 409: hanya status failed
)

// StatusClientClosedRequest (499, konvensi nginx): client memutus koneksi sebelum
// response siap. Body-nya tidak akan terbaca; status ini ada untuk log (level warn, bukan error).
const StatusClientClosedRequest = 499

type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

// Error menulis response error dan menghentikan handler chain berikutnya.
func Error(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, ErrorEnvelope{Error: ErrorBody{Code: code, Message: message}})
}

// ContextError menangani error akibat context request selesai. Mengembalikan false
// jika err bukan error context, sehingga pemanggil bisa lanjut ke pemetaan lain.
//   - context.Canceled         → 499: client pergi, bukan kesalahan server.
//   - context.DeadlineExceeded → 503 + Retry-After: server sedang penuh (mis. antrean hashing).
func ContextError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, context.Canceled):
		Error(c, StatusClientClosedRequest, CodeClientClosed, "Request dibatalkan oleh client")
	case errors.Is(err, context.DeadlineExceeded):
		c.Header("Retry-After", "1")
		Error(c, http.StatusServiceUnavailable, CodeUnavailable, "Server sedang sibuk, coba lagi sebentar")
	default:
		return false
	}
	return true
}

// DataEnvelope membungkus response sukses resource: { "data": ... }. Ruang untuk "meta"
// (pagination) di endpoint list tanpa mengubah bentuk yang sudah dipakai client.
type DataEnvelope struct {
	Data any `json:"data"`
	Meta any `json:"meta,omitempty"` // hanya di endpoint daftar: { "next_cursor": string|null }
}

// Data menulis response sukses dalam envelope { "data": v }.
func Data(c *gin.Context, status int, v any) {
	c.JSON(status, DataEnvelope{Data: v})
}

// List menulis response koleksi: { "data": [...], "meta": {...} } (mis. cursor pagination).
func List(c *gin.Context, status int, items, meta any) {
	c.JSON(status, DataEnvelope{Data: items, Meta: meta})
}

func InternalError(c *gin.Context) {
	Error(c, http.StatusInternalServerError, CodeInternal, "Terjadi kesalahan internal")
}
