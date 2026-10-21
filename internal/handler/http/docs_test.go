package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/apidocs"
	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/middleware"
)

// Spec OpenAPI ditulis tangan sebagai anotasi swag, jadi bisa basi diam-diam. Test di file ini
// mengunci spec ke router sungguhan dan ke routePolicy (pola sama dengan TestRBAC_*): route baru
// tanpa anotasi, anotasi untuk route yang sudah dihapus, atau skema autentikasi / header
// Idempotency-Key / respons 401·403·429 yang tidak sesuai kenyataan → test gagal.
// `make docs-check` (CI) menjaga swagger.json sama dengan hasil generate anotasi saat ini.

type specParameter struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required"`
}

type specOperation struct {
	Security   []map[string][]string      `json:"security"`
	Parameters []specParameter            `json:"parameters"`
	Responses  map[string]json.RawMessage `json:"responses"`
}

type apiSpec struct {
	BasePath    string                              `json:"basePath"`
	Paths       map[string]map[string]specOperation `json:"paths"`
	Definitions map[string]json.RawMessage          `json:"definitions"`
}

func loadSpec(t *testing.T) apiSpec {
	t.Helper()
	var s apiSpec
	if err := json.Unmarshal(apidocs.Spec, &s); err != nil {
		t.Fatalf("swagger.json tidak valid: %v", err)
	}
	return s
}

var specParam = regexp.MustCompile(`\{(\w+)\}`)

// operations: "METHOD /api/path/:param" → operasi, format sama dengan registeredRoutes.
func (s apiSpec) operations() map[string]specOperation {
	out := map[string]specOperation{}
	for path, ops := range s.Paths {
		ginPath := s.BasePath + specParam.ReplaceAllString(path, ":$1")
		for method, op := range ops {
			out[strings.ToUpper(method)+" "+ginPath] = op
		}
	}
	return out
}

// isDocsRoute: route Swagger UI sendiri tidak didokumentasikan di spec.
func isDocsRoute(route string) bool { return strings.HasPrefix(route, "GET /api/docs/") }

func TestAPIDocs_SpecMatchesRoutes(t *testing.T) {
	app := newTestApp(t) // semua flag menyala: route ber-flag ikut terdokumentasi
	ops := loadSpec(t).operations()
	routes := registeredRoutes(t, app.router)
	for _, r := range routes {
		if _, ok := ops[r]; !ok && !isDocsRoute(r) {
			t.Errorf("route %q belum didokumentasikan — tambah anotasi swag di handler-nya lalu `make docs`", r)
		}
	}
	for r := range ops {
		if !slices.Contains(routes, r) {
			t.Errorf("spec mendokumentasikan %q yang tidak terdaftar di router (anotasi @Router basi?)", r)
		}
	}
}

// Skema autentikasi & respons wajib di spec diturunkan dari routePolicy — satu sumber kebenaran.
func TestAPIDocs_SecurityMatchesPolicy(t *testing.T) {
	for route, op := range loadSpec(t).operations() {
		policy, ok := routePolicy[route]
		if !ok {
			continue // dilaporkan TestAPIDocs_SpecMatchesRoutes / TestRBAC_EveryRouteHasPolicy
		}
		var schemes []string
		for _, req := range op.Security {
			for name := range req {
				schemes = append(schemes, name)
			}
		}
		var want []string
		switch {
		case policy.public:
		case policy.apiKey:
			want = []string{"MerchantAPIKey"}
		default:
			want = []string{"BearerAuth"}
		}
		if !slices.Equal(schemes, want) {
			t.Errorf("%s: @Security %v; routePolicy menuntut %v", route, schemes, want)
		}
		requireResponse := func(code, why string) {
			if _, ok := op.Responses[code]; !ok {
				t.Errorf("%s: respons %s tidak didokumentasikan (%s)", route, code, why)
			}
		}
		if !policy.public {
			requireResponse("401", "route terautentikasi")
		}
		if len(policy.roles) > 0 {
			requireResponse("403", "route dibatasi role")
		}
		if len(policy.limits) > 0 {
			requireResponse("429", "route ber-rate limit")
		}
	}
}

// Header Idempotency-Key terdokumentasi wajib ⇔ middleware.Idempotency benar-benar terpasang.
// Dideteksi dari perilaku: request pemanggil sah TANPA header → 400 khas middleware Idempotency.
func TestAPIDocs_IdempotencyHeaderMatchesMiddleware(t *testing.T) {
	app := newTestApp(t)
	ops := loadSpec(t).operations()
	for _, route := range registeredRoutes(t, app.router) {
		op, ok := ops[route]
		if !ok {
			continue
		}
		documented := slices.ContainsFunc(op.Parameters, func(p specParameter) bool {
			return p.In == "header" && p.Name == middleware.HeaderIdempotencyKey && p.Required
		})

		policy := routePolicy[route]
		method, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		switch {
		case policy.public:
		case policy.apiKey:
			req.Header.Set("Authorization", "Bearer "+app.merchantAPIKey(t))
		default:
			role := domain.RoleUser
			if len(policy.roles) > 0 {
				role = policy.roles[0]
			}
			tok, _, _ := app.tokens.Issue(uuid.Must(uuid.NewV7()), string(role))
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		app.router.ServeHTTP(w, req)
		enforced := w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "Header "+middleware.HeaderIdempotencyKey+" wajib")

		if documented != enforced {
			t.Errorf("%s: Idempotency-Key terdokumentasi wajib=%v, ditegakkan middleware=%v (status %d)",
				route, documented, enforced, w.Code)
		}
	}
}

// domain.Money ter-serialize sebagai string desimal; tanpa override .swaggo swag membuatnya
// integer (bahkan dengan enum MaxMoney). Definisi domain.Money di spec = override tidak berlaku.
func TestAPIDocs_MoneyIsString(t *testing.T) {
	s := loadSpec(t)
	if _, ok := s.Definitions["domain.Money"]; ok {
		t.Fatal("spec memuat definisi domain.Money (integer) — override `.swaggo` tidak berlaku")
	}
	var balance struct {
		Properties map[string]struct{ Type string } `json:"properties"`
	}
	if err := json.Unmarshal(s.Definitions["http.balanceResponse"], &balance); err != nil {
		t.Fatal(err)
	}
	if got := balance.Properties["balance"].Type; got != "string" {
		t.Errorf("balance bertipe %q; want string", got)
	}
}

func TestAPIDocs_Serving(t *testing.T) {
	app := newTestApp(t)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil)) // publik: tanpa token
		return w
	}

	ui := get("/api/docs/")
	if ui.Code != http.StatusOK || !strings.HasPrefix(ui.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("UI: status %d, Content-Type %q", ui.Code, ui.Header().Get("Content-Type"))
	}
	if csp := ui.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("CSP = %q; want aset & koneksi hanya ke origin sendiri", csp)
	}
	if !strings.Contains(ui.Body.String(), `src="swagger-initializer.js"`) {
		t.Error("UI tidak memuat initializer milik PaySim")
	}

	if init := get("/api/docs/swagger-initializer.js"); !strings.Contains(init.Body.String(), `url: "openapi.json"`) || strings.Contains(init.Body.String(), "petstore") {
		t.Errorf("initializer harus memuat spec PaySim, body=%s", init.Body)
	}

	spec := get("/api/docs/openapi.json")
	if spec.Code != http.StatusOK || spec.Body.String() != string(apidocs.Spec) {
		t.Errorf("openapi.json: status %d, isi sama dengan apidocs.Spec=%v", spec.Code, spec.Body.String() == string(apidocs.Spec))
	}

	asset := get("/api/docs/swagger-ui-bundle.js")
	if asset.Code != http.StatusOK || !strings.Contains(asset.Header().Get("Content-Type"), "javascript") || asset.Body.Len() < 100_000 {
		t.Errorf("aset swagger-ui: status %d, Content-Type %q, %d byte", asset.Code, asset.Header().Get("Content-Type"), asset.Body.Len())
	}

	// Hanya aset swagger-ui yang ada: file asing, halaman OAuth (tidak dipakai), dan path traversal → 404.
	for _, p := range []string{"/api/docs/tidak-ada.js", "/api/docs/oauth2-redirect.html", "/api/docs/../../go.mod", "/api/docs/%2e%2e/config"} {
		if w := get(p); w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d; want 404", p, w.Code)
		}
	}
}
