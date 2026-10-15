// Package http berisi Gin handler, router, dan DTO request/response.
package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

type RouterDeps struct {
	Logger *zap.Logger
	Health *HealthHandler
	Auth   *AuthHandler
}

// NewRouter merakit middleware global dan seluruh route API.
// Semua route publik berada di bawah /api agar cocok dengan reverse proxy Caddy.
func NewRouter(d RouterDeps) *gin.Engine {
	r := gin.New()
	r.HandleMethodNotAllowed = true
	r.Use(
		middleware.RequestID(),
		middleware.Logger(d.Logger),
		middleware.Recovery(d.Logger),
	)

	r.NoRoute(func(c *gin.Context) {
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "Endpoint tidak ditemukan")
	})
	r.NoMethod(func(c *gin.Context) {
		response.Error(c, http.StatusMethodNotAllowed, response.CodeMethodNotAllowed, "Method tidak diizinkan")
	})

	api := r.Group("/api")
	{
		api.GET("/health/live", d.Health.Live)
		api.GET("/health/ready", d.Health.Ready)
	}

	authGroup := api.Group("/auth")
	{
		authGroup.POST("/register", d.Auth.RegisterUser)
		authGroup.POST("/register/merchant", d.Auth.RegisterMerchant)
	}

	return r
}
