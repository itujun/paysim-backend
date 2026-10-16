package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// access mendeskripsikan siapa yang boleh memanggil sebuah route.
type access struct {
	public bool          // tanpa autentikasi
	roles  []domain.Role // kosong & !public = semua role yang terautentikasi
	// flag: nama env feature flag; route hanya terdaftar bila flag menyala (mati → 404 natural).
	flag string
}

const flagSimulatedTopup = "ENABLE_SIMULATED_TOPUP"

// routerConfigs: setiap konfigurasi router yang bisa terjadi di deployment. Test kebijakan akses
// dijalankan untuk semuanya — route ber-flag wajib hilang saat flag mati.
var routerConfigs = map[string]appOptions{
	"semua flag menyala": {simulatedTopup: true},
	"semua flag mati":    {simulatedTopup: false},
}

func (o appOptions) enabled(flag string) bool {
	switch flag {
	case "":
		return true
	case flagSimulatedTopup:
		return o.simulatedTopup
	}
	panic("flag tidak dikenal di routePolicy: " + flag)
}

var (
	public        = access{public: true}
	authenticated = access{}
)

// routePolicy adalah KONTRAK hak akses seluruh API. Setiap route yang terdaftar di router
// WAJIB ada di sini — route baru tanpa entri membuat TestRBAC_EveryRouteHasPolicy gagal,
// sehingga lupa memasang Auth/RequireRole langsung ketahuan saat test, bukan di production.
var routePolicy = map[string]access{
	"GET /api/health/live":             public,
	"GET /api/health/ready":            public,
	"GET /api/config":                  public, // sinyal fitur untuk frontend, dibaca sebelum login
	"POST /api/auth/register":          public,
	"POST /api/auth/register/merchant": public,
	"POST /api/auth/login":             public,
	"POST /api/auth/refresh":           public, // diautentikasi oleh cookie refresh, bukan access token
	"POST /api/auth/logout":            public, // idem; harus bisa walau access token kedaluwarsa
	"POST /api/webhooks/midtrans":      public, // diautentikasi signature_key Midtrans, bukan access token
	"GET /api/auth/me":                 authenticated,
	"POST /api/auth/logout-all":        authenticated,
	"GET /api/wallet/balance":          {roles: []domain.Role{domain.RoleUser}},
	"POST /api/wallet/transfer":        {roles: []domain.Role{domain.RoleUser}},
	"POST /api/wallet/topup":           {roles: []domain.Role{domain.RoleUser}},
	"GET /api/wallet/topups/:id":       {roles: []domain.Role{domain.RoleUser}},
	"GET /api/wallet/transactions":     {roles: []domain.Role{domain.RoleUser}},
	"POST /api/wallet/topup/simulated": {roles: []domain.Role{domain.RoleUser}, flag: flagSimulatedTopup},
}

func registeredRoutes(t *testing.T, h http.Handler) []string {
	t.Helper()
	engine, ok := h.(*gin.Engine)
	if !ok {
		t.Fatal("router bukan *gin.Engine")
	}
	var out []string
	for _, r := range engine.Routes() {
		out = append(out, r.Method+" "+r.Path)
	}
	slices.Sort(out)
	return out
}

func TestRBAC_EveryRouteHasPolicy(t *testing.T) {
	for cfgName, opts := range routerConfigs {
		t.Run(cfgName, func(t *testing.T) {
			app := newTestAppWith(t, opts)
			routes := registeredRoutes(t, app.router)
			for _, r := range routes {
				if _, ok := routePolicy[r]; !ok {
					t.Errorf("route %q belum punya kebijakan akses di routePolicy — tentukan public/authenticated/only(role)", r)
				}
			}
			for r, policy := range routePolicy {
				registered := slices.Contains(routes, r)
				switch on := opts.enabled(policy.flag); {
				case on && !registered:
					t.Errorf("routePolicy berisi %q yang tidak terdaftar di router (route dihapus/diganti nama?)", r)
				case !on && registered:
					t.Errorf("route %q terdaftar padahal flag %s mati", r, policy.flag)
				case !on:
					// Flag mati: tidak ada jejak route sama sekali, bahkan untuk pemanggil sah.
					method, path, _ := strings.Cut(r, " ")
					req := httptest.NewRequest(method, path, strings.NewReader("{}"))
					tok, _, _ := app.tokens.Issue(uuid.Must(uuid.NewV7()), string(domain.RoleUser))
					req.Header.Set("Authorization", "Bearer "+tok)
					w := httptest.NewRecorder()
					app.router.ServeHTTP(w, req)
					if w.Code != http.StatusNotFound {
						t.Errorf("%s saat flag mati: status %d; want 404", r, w.Code)
					}
				}
			}
		})
	}
}

// TestRBAC_Matrix: setiap route × setiap jenis pemanggil. Yang diuji hanya apakah request
// DIHADANG lapisan auth/RBAC — status bisnis setelahnya (400, 204, dll.) bukan urusan test ini.
func TestRBAC_Matrix(t *testing.T) {
	for cfgName, opts := range routerConfigs {
		t.Run(cfgName, func(t *testing.T) { runRBACMatrix(t, newTestAppWith(t, opts)) })
	}
}

func runRBACMatrix(t *testing.T, app *testApp) {
	t.Helper()
	callers := map[string]string{"anonim": ""} // nama → access token
	for _, role := range []domain.Role{domain.RoleUser, domain.RoleMerchant, domain.RoleAdmin} {
		u := domain.User{Email: string(role) + "@mail.com", PasswordHash: "x", Role: role}
		if err := app.users.CreateWithWallet(context.Background(), &u); err != nil {
			t.Fatal(err)
		}
		tok, _, _ := app.tokens.Issue(u.ID, string(role))
		callers[string(role)] = tok
	}

	for _, route := range registeredRoutes(t, app.router) {
		policy := routePolicy[route]
		method, path, _ := strings.Cut(route, " ")
		for name, token := range callers {
			t.Run(route+"/"+name, func(t *testing.T) {
				req := httptest.NewRequest(method, path, strings.NewReader("{}"))
				req.Header.Set("Content-Type", "application/json")
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				app.router.ServeHTTP(w, req)

				// Ditolak middleware Auth: 401 + WWW-Authenticate (handler tidak pernah memasang header ini).
				blockedByAuth := w.Code == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") != ""
				blockedByRBAC := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), response.CodeForbidden)

				wantAuth := !policy.public && token == ""
				wantRBAC := !wantAuth && len(policy.roles) > 0 && !slices.Contains(policy.roles, domain.Role(name))
				if blockedByAuth != wantAuth || blockedByRBAC != wantRBAC {
					t.Fatalf("status %d: diblok Auth=%v RBAC=%v; want Auth=%v RBAC=%v (body=%s)",
						w.Code, blockedByAuth, blockedByRBAC, wantAuth, wantRBAC, w.Body)
				}
			})
		}
	}
}
