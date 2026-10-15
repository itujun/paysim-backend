package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// Panic di handler → 500 dengan format error standar (tanpa detail panic ke client),
// dan detailnya tercatat di log beserta stack trace.
func TestRecovery_PanicBecomes500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core, logs := observer.New(zap.ErrorLevel)
	r := gin.New()
	r.Use(Recovery(zap.New(core)))
	r.GET("/boom", func(*gin.Context) { panic("rahasia internal: koneksi db=postgres://u:p@x") })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil))

	var env response.ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusInternalServerError || env.Error.Code != response.CodeInternal {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	if body := w.Body.String(); strings.Contains(body, "rahasia") || strings.Contains(body, "postgres://") {
		t.Fatal("detail panic bocor ke client")
	}
	if logs.Len() != 1 {
		t.Fatalf("panic harus tercatat tepat sekali di log, dapat %d", logs.Len())
	}
}
