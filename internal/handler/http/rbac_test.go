package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

// access mendeskripsikan siapa yang boleh memanggil sebuah route.
type access struct {
	public bool          // tanpa autentikasi
	roles  []domain.Role // kosong & !public = semua role yang terautentikasi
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
	routes := registeredRoutes(t, newTestApp(t).router)
	for _, r := range routes {
		if _, ok := routePolicy[r]; !ok {
			t.Errorf("route %q belum punya kebijakan akses di routePolicy — tentukan public/authenticated/only(role)", r)
		}
	}
	for r := range routePolicy {
		if !slices.Contains(routes, r) {
			t.Errorf("routePolicy berisi %q yang tidak terdaftar di router (route dihapus/diganti nama?)", r)
		}
	}
}

// TestRBAC_Matrix: setiap route × setiap jenis pemanggil. Yang diuji hanya apakah request
// DIHADANG lapisan auth/RBAC — status bisnis setelahnya (400, 204, dll.) bukan urusan test ini.
func TestRBAC_Matrix(t *testing.T) {
	app := newTestApp(t)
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
