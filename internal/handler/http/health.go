package http

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Pinger adalah dependency yang bisa dicek ketersediaannya (PostgreSQL, Redis, ...).
type Pinger interface {
	Ping(ctx context.Context) error
}

type HealthHandler struct {
	deps    map[string]Pinger
	timeout time.Duration
}

func NewHealthHandler(deps map[string]Pinger) *HealthHandler {
	return &HealthHandler{deps: deps, timeout: 2 * time.Second}
}

type healthResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

// Live: proses hidup & bisa melayani HTTP (tanpa cek dependency).
//
//	@Summary	Liveness probe
//	@Tags		Health
//	@Produce	json
//	@Success	200	{object}	healthResponse
//	@Router		/health/live [get]
func (h *HealthHandler) Live(c *gin.Context) {
	c.JSON(http.StatusOK, healthResponse{Status: "ok"})
}

// Ready: semua dependency bisa dijangkau. 503 jika salah satu gagal.
//
//	@Summary	Readiness probe (Postgres & Redis)
//	@Tags		Health
//	@Produce	json
//	@Success	200	{object}	healthResponse
//	@Failure	503	{object}	healthResponse	"status degraded"
//	@Router		/health/ready [get]
func (h *HealthHandler) Ready(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.timeout)
	defer cancel()

	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		checks = make(map[string]string, len(h.deps))
		ok     = true
	)
	for name, dep := range h.deps {
		wg.Go(func() {
			result := "up"
			if err := dep.Ping(ctx); err != nil {
				result = "down"
			}
			mu.Lock()
			defer mu.Unlock()
			checks[name] = result
			ok = ok && result == "up"
		})
	}
	wg.Wait()

	status, body := http.StatusOK, healthResponse{Status: "ok", Checks: checks}
	if !ok {
		status, body.Status = http.StatusServiceUnavailable, "degraded"
	}
	c.JSON(status, body)
}
