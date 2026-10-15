package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// maxJSONBody membatasi ukuran body agar client tidak bisa menghabiskan memori server.
const maxJSONBody = 64 << 10 // 64 KiB

// bindJSON mem-parse body JSON ke dst. Jika gagal, langsung menulis 400 dan mengembalikan false.
// Hanya memeriksa bentuk JSON; aturan isi field divalidasi di usecase (satu sumber aturan).
// Pengecualian: format nominal (domain.Money) yang salah dilaporkan sebagai VALIDATION_ERROR
// dengan contoh format, karena aturan "string desimal" tidak tertebak dari pesan generik.
func bindJSON(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody)
	err := c.ShouldBindJSON(dst)
	switch {
	case err == nil:
		return true
	case errors.Is(err, domain.ErrInvalidMoney):
		response.Error(c, http.StatusBadRequest, response.CodeValidation,
			`Nominal harus string desimal maksimal 2 digit di belakang titik, mis. "150000.00"`)
	default:
		response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Body request harus JSON valid (maks 64 KiB)")
	}
	return false
}

// writeValidationError menulis 400 VALIDATION_ERROR bila err adalah domain.ValidationError.
// Dipakai semua handler agar pemetaan error validasi usecase hanya ada di satu tempat.
func writeValidationError(c *gin.Context, err error) bool {
	var ve *domain.ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	response.Error(c, http.StatusBadRequest, response.CodeValidation, ve.Error())
	return true
}
