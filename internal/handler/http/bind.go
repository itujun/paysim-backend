package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// maxJSONBody membatasi ukuran body agar client tidak bisa menghabiskan memori server.
const maxJSONBody = 64 << 10 // 64 KiB

// bindJSON mem-parse body JSON ke dst. Jika gagal, langsung menulis 400 dan mengembalikan false.
// Hanya memeriksa bentuk JSON; aturan isi field divalidasi di usecase (satu sumber aturan).
func bindJSON(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody)
	if err := c.ShouldBindJSON(dst); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Body request harus JSON valid (maks 64 KiB)")
		return false
	}
	return true
}
