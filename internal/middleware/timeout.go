package middleware

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
)

// Timeout memasang deadline pada ctx request. Semua yang menghormati ctx (query DB,
// antrean semaphore hashing, panggilan HTTP keluar) berhenti saat deadline lewat
// dan mengembalikan context.DeadlineExceeded → dipetakan handler ke 503.
//
// Sengaja tidak menulis response sendiri (berbeda dengan pola gin-contrib/timeout)
// agar tidak ada dua goroutine yang berebut menulis ke ResponseWriter.
func Timeout(d time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), d)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
