package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTimeout_SetsDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Timeout(30 * time.Millisecond))

	var gotErr error
	var hadDeadline bool
	r.GET("/", func(c *gin.Context) {
		_, hadDeadline = c.Request.Context().Deadline()
		select { // meniru pekerjaan yang menghormati ctx (mis. antrean semaphore)
		case <-c.Request.Context().Done():
			gotErr = c.Request.Context().Err()
		case <-time.After(time.Second):
		}
		c.Status(http.StatusOK)
	})

	start := time.Now()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if !hadDeadline || !errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("deadline=%v err=%v; want DeadlineExceeded", hadDeadline, gotErr)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("handler tidak berhenti saat deadline: %v", elapsed)
	}
}
