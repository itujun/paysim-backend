package middleware

import (
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	HeaderRequestID = "X-Request-ID"
	ctxKeyRequestID = "request_id"
)

// Batasi ID dari client supaya tidak bisa menyuntikkan nilai aneh ke log.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID memakai X-Request-ID dari client jika valid, atau membuat UUIDv7 baru,
// lalu menyimpannya di context dan mengembalikannya lewat response header.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(HeaderRequestID)
		if !validRequestID.MatchString(id) {
			id = uuid.Must(uuid.NewV7()).String()
		}
		c.Set(ctxKeyRequestID, id)
		c.Header(HeaderRequestID, id)
		c.Next()
	}
}

// GetRequestID mengambil request ID dari gin context (kosong jika middleware belum jalan).
func GetRequestID(c *gin.Context) string {
	return c.GetString(ctxKeyRequestID)
}
