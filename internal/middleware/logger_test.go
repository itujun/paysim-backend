package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestLogger_Levels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		withErr bool
		want    zapcore.Level
	}{
		{"200", http.StatusOK, false, zapcore.InfoLevel},
		{"404", http.StatusNotFound, false, zapcore.WarnLevel},
		{"401 + error", http.StatusUnauthorized, true, zapcore.WarnLevel},
		{"500", http.StatusInternalServerError, true, zapcore.ErrorLevel},
		// 2xx dengan c.Error = anomali yang sengaja dibalas sukses → harus ERROR.
		{"200 + error", http.StatusOK, true, zapcore.ErrorLevel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			r := gin.New()
			r.Use(Logger(zap.New(core)))
			r.GET("/", func(c *gin.Context) {
				if tc.withErr {
					_ = c.Error(errors.New("anomali"))
				}
				c.Status(tc.status)
			})
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

			if logs.Len() != 1 || logs.All()[0].Level != tc.want {
				t.Fatalf("log = %+v; want satu entri level %s", logs.All(), tc.want)
			}
		})
	}
}
