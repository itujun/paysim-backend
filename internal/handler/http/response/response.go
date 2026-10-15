// Package response menyeragamkan bentuk response HTTP, terutama format error tunggal:
// { "error": { "code": "KODE_ERROR", "message": "Pesan deskriptif" } }
package response

import (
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

	// 409 = konflik state; jenis konfliknya dibedakan lewat code.
	// TODO(T4.2): rate limit /auth/register & /auth/login — 409 ini membuka celah enumerasi email.
	CodeEmailAlreadyExists = "EMAIL_ALREADY_EXISTS"
)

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

func InternalError(c *gin.Context) {
	Error(c, http.StatusInternalServerError, CodeInternal, "Terjadi kesalahan internal")
}
