package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/internal/observability"
)

type pingerFunc func(ctx context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

var (
	up   = pingerFunc(func(context.Context) error { return nil })
	down = pingerFunc(func(context.Context) error { return errors.New("connection refused") })
)

func init() { gin.SetMode(gin.TestMode) }

func newTestRouter(deps map[string]Pinger) *gin.Engine {
	return NewRouter(RouterDeps{Logger: zap.NewNop(), Health: NewHealthHandler(deps)})
}

func do(t *testing.T, r http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func TestHealthReady(t *testing.T) {
	tests := []struct {
		name       string
		deps       map[string]Pinger
		wantStatus int
		wantBody   string
	}{
		{"semua up", map[string]Pinger{"postgres": up, "redis": up}, http.StatusOK, "ok"},
		{"redis down", map[string]Pinger{"postgres": up, "redis": down}, http.StatusServiceUnavailable, "degraded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(t, newTestRouter(tt.deps), http.MethodGet, "/api/health/ready")
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			var body healthResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Status != tt.wantBody {
				t.Errorf("status body = %q, want %q", body.Status, tt.wantBody)
			}
		})
	}
}

func TestHealthLive_SetsRequestID(t *testing.T) {
	w := do(t, newTestRouter(nil), http.MethodGet, "/api/health/live")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if w.Header().Get(middleware.HeaderRequestID) == "" {
		t.Error("header X-Request-ID kosong")
	}
}

func TestErrorFormat(t *testing.T) {
	tests := []struct {
		name, method, path, wantCode string
		wantStatus                   int
	}{
		{"route tidak ada", http.MethodGet, "/api/nope", response.CodeNotFound, http.StatusNotFound},
		{"method salah", http.MethodPost, "/api/health/live", response.CodeMethodNotAllowed, http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(t, newTestRouter(nil), tt.method, tt.path)
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			var env response.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Code != tt.wantCode || env.Error.Message == "" {
				t.Errorf("error body = %+v", env.Error)
			}
		})
	}
}

// Middleware metrik terpasang paling luar di router asli: route terdaftar tercatat dengan
// template-nya, NoRoute sebagai "unmatched" — status = yang benar-benar dikirim ke klien.
func TestRouter_MetricsMiddleware(t *testing.T) {
	m := observability.New()
	r := NewRouter(RouterDeps{Logger: zap.NewNop(), Health: NewHealthHandler(nil), Metrics: m.HTTP()})
	do(t, r, http.MethodGet, "/api/health/live")
	do(t, r, http.MethodGet, "/api/tidak-ada/123")

	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, want := range []string{
		`paysim_http_requests_total{method="GET",route="/api/health/live",status="200"} 1`,
		`paysim_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("tidak ada %q", want)
		}
	}
}
