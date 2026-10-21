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
	apiKey bool          // diautentikasi API key merchant (Payment API), BUKAN access token
	roles  []domain.Role // kosong & !public = semua role yang terautentikasi
	// flag: nama env feature flag; route hanya terdaftar bila flag menyala (mati → 404 natural).
	flag string
	// limits: nama policy rate limit yang wajib terpasang (urut sesuai chain), ATAU exempt berisi
	// alasan eksplisit tanpa limit. Salah satu wajib diisi — route baru tidak bisa lahir tanpa
	// keputusan rate limit (TestRateLimit_EveryRouteHasPolicy).
	limits []string
	exempt string
}

func (a access) limited(names ...string) access { a.limits = names; return a }
func (a access) exemptLimit(why string) access  { a.exempt = why; return a }

const (
	flagSimulatedTopup = "ENABLE_SIMULATED_TOPUP"
	flagAPIDocs        = "ENABLE_API_DOCS"
)

// apiKeyCaller: nama pemanggil ber-API key merchant di matriks RBAC.
const apiKeyCaller = "merchant (API key)"

// routerConfigs: setiap konfigurasi router yang bisa terjadi di deployment. Test kebijakan akses
// dijalankan untuk semuanya — route ber-flag wajib hilang saat flag mati.
var routerConfigs = map[string]appOptions{
	"semua flag menyala": {simulatedTopup: true, apiDocs: true},
	"semua flag mati":    {simulatedTopup: false, apiDocs: false},
}

func (o appOptions) enabled(flag string) bool {
	switch flag {
	case "":
		return true
	case flagSimulatedTopup:
		return o.simulatedTopup
	case flagAPIDocs:
		return o.apiDocs
	}
	panic("flag tidak dikenal di routePolicy: " + flag)
}

var (
	public        = access{public: true}
	authenticated = access{}
	userOnly      = access{roles: []domain.Role{domain.RoleUser}}
	merchantOnly  = access{roles: []domain.Role{domain.RoleMerchant}}
	merchantKey   = access{apiKey: true}
	adminOnly     = access{roles: []domain.Role{domain.RoleAdmin}}
)

// routePolicy adalah KONTRAK hak akses seluruh API. Setiap route yang terdaftar di router
// WAJIB ada di sini — route baru tanpa entri membuat TestRBAC_EveryRouteHasPolicy gagal,
// sehingga lupa memasang Auth/RequireRole langsung ketahuan saat test, bukan di production.
var routePolicy = map[string]access{
	"GET /api/health/live":  public.exemptLimit("probe orkestrator, tanpa I/O"),
	"GET /api/health/ready": public.exemptLimit("probe orkestrator; ping DB/Redis dibatasi deadline sendiri"),
	"GET /api/config":       public.exemptLimit("tanpa DB, Cache-Control public"), // sinyal fitur untuk frontend, dibaca sebelum login
	// Swagger UI + spec: aset statis ter-embed, tanpa I/O & tanpa data pengguna.
	"GET /api/docs/*file":              access{public: true, flag: flagAPIDocs}.exemptLimit("aset statis ter-embed, tanpa I/O"),
	"POST /api/auth/register":          public.limited(rlRegister),
	"POST /api/auth/register/merchant": public.limited(rlRegister), // berbagi jatah dengan register user
	"POST /api/auth/login":             public.limited(rlLogin, rlLoginEmail),
	"POST /api/auth/refresh":           public.limited(rlRefresh), // diautentikasi oleh cookie refresh, bukan access token
	// idem; harus bisa walau access token kedaluwarsa. Limit longgar per IP (30/menit) hanya meredam
	// banjir query DB dari endpoint publik; logout sah tidak pernah mendekati angka itu.
	"POST /api/auth/logout": public.limited(rlLogout),
	// Diautentikasi signature_key Midtrans; IP pengirim = IP Midtrans (bukan klien kita) — retry
	// notifikasi sah tidak boleh ditolak 429.
	"POST /api/webhooks/midtrans":      public.exemptLimit("signature Midtrans; retry gateway tidak boleh 429"),
	"GET /api/auth/me":                 authenticated.exemptLimit("baca, per token"),
	"POST /api/auth/logout-all":        authenticated.exemptLimit("hanya mencabut sesi milik sendiri"),
	"GET /api/wallet/balance":          userOnly.exemptLimit("baca, per token"),
	"POST /api/wallet/transfer":        userOnly.limited(rlTransfer),
	"POST /api/wallet/topup":           userOnly.limited(rlTopup), // tiap request = transaksi Snap Midtrans
	"GET /api/wallet/topups/:id":       userOnly.exemptLimit("baca, dipolling frontend"),
	"GET /api/wallet/transactions":     userOnly.exemptLimit("baca, keyset pagination"),
	"POST /api/wallet/topup/simulated": access{roles: []domain.Role{domain.RoleUser}, flag: flagSimulatedTopup}.limited(rlSimulatedTopup),
	// Satu usecase, dua pintu: Payment API (API key) & dashboard merchant (JWT), satu jatah.
	"POST /api/payments":          merchantKey.limited(rlPaymentCreate),
	"POST /api/merchant/payments": merchantOnly.limited(rlPaymentCreate),
	"GET /api/merchant/profile":   merchantOnly.exemptLimit("baca, per token"),
	"GET /api/merchant/payments":  merchantOnly.exemptLimit("baca, keyset pagination"),
	// Checkout invoice oleh user (path /payments sama dengan Payment API, autentikasi JWT).
	"GET /api/payments/:id":                    userOnly.exemptLimit("baca, halaman checkout"),
	"POST /api/payments/:id/pay":               userOnly.limited(rlCheckout),
	"POST /api/merchant/webhook-secret/rotate": merchantOnly.limited(rlWebhookSecret),
	"POST /api/merchant/api-key/rotate":        merchantOnly.limited(rlAPIKey),
	"GET /api/merchant/refunds":                merchantOnly.exemptLimit("baca"),
	"PATCH /api/merchant/callback-url":         merchantOnly.limited(rlMerchantConfig),
	// Refund: dua pintu, satu jatah per merchant.
	"POST /api/payments/:id/refund":          merchantKey.limited(rlRefund),
	"POST /api/merchant/payments/:id/refund": merchantOnly.limited(rlRefund),
	// Panel admin.
	"GET /api/admin/users":               adminOnly.exemptLimit("baca, panel admin"),
	"PATCH /api/admin/users/:id/status":  adminOnly.limited(rlAdminWrite),
	"GET /api/admin/transactions":        adminOnly.exemptLimit("baca, panel admin"),
	"GET /api/admin/webhooks":            adminOnly.exemptLimit("baca, panel admin"),
	"GET /api/admin/refunds":             adminOnly.exemptLimit("baca, panel admin"),
	"POST /api/admin/webhooks/:id/retry": adminOnly.limited(rlAdminWrite),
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
	callers := map[string]string{"anonim": ""} // nama → isi header Authorization (tanpa "Bearer ")
	for _, role := range []domain.Role{domain.RoleUser, domain.RoleMerchant, domain.RoleAdmin} {
		u := domain.User{Email: string(role) + "@mail.com", PasswordHash: "x", Role: role}
		if err := app.users.CreateWithWallet(context.Background(), &u); err != nil {
			t.Fatal(err)
		}
		tok, _, _ := app.tokens.Issue(u.ID, string(role))
		callers[string(role)] = tok
	}
	// API key merchant sah: hanya membuka route apiKey; di route JWT diperlakukan token tidak valid.
	callers[apiKeyCaller] = app.merchantAPIKey(t)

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

				var wantAuth bool
				switch {
				case policy.public:
				case policy.apiKey: // access token (role apa pun) tidak membuka Payment API
					wantAuth = name != apiKeyCaller
				default: // API key tidak membuka route JWT
					wantAuth = token == "" || name == apiKeyCaller
				}
				wantRBAC := !wantAuth && len(policy.roles) > 0 && !slices.Contains(policy.roles, domain.Role(name))
				if blockedByAuth != wantAuth || blockedByRBAC != wantRBAC {
					t.Fatalf("status %d: diblok Auth=%v RBAC=%v; want Auth=%v RBAC=%v (body=%s)",
						w.Code, blockedByAuth, blockedByRBAC, wantAuth, wantRBAC, w.Body)
				}
			})
		}
	}
}
