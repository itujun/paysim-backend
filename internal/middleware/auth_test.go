package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
)

// fakeVerifier: token "ok-<role>" valid, "expired" kedaluwarsa, selain itu tidak valid.
type fakeVerifier struct{ userID uuid.UUID }

func (f fakeVerifier) Verify(token string) (accesstoken.Claims, error) {
	switch token {
	case "ok-user", "ok-merchant", "ok-admin", "ok-alien":
		return accesstoken.Claims{UserID: f.userID, Role: token[3:], ID: "jti"}, nil
	case "expired":
		return accesstoken.Claims{}, fmt.Errorf("%w: %w", accesstoken.ErrInvalidToken, accesstoken.ErrExpired)
	}
	return accesstoken.Claims{}, accesstoken.ErrInvalidToken
}

var testUserID = uuid.Must(uuid.NewV7())

// newProtectedRouter: /me (semua role terautentikasi), /merchant-only, /staff (merchant|admin).
func newProtectedRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	echo := func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		c.JSON(http.StatusOK, gin.H{"ok": ok, "user_id": p.UserID, "role": p.Role})
	}
	authed := r.Group("", Auth(fakeVerifier{userID: testUserID}))
	authed.GET("/me", echo)
	authed.GET("/merchant-only", RequireRole(domain.RoleMerchant), echo)
	authed.GET("/staff", RequireRole(domain.RoleMerchant, domain.RoleAdmin), echo)
	r.GET("/misconfigured", RequireRole(domain.RoleAdmin), echo) // RequireRole tanpa Auth
	return r
}

func get(r http.Handler, path, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func errCode(w *httptest.ResponseRecorder) string {
	var env response.ErrorEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env.Error.Code
}

func TestAuth(t *testing.T) {
	r := newProtectedRouter()
	cases := []struct {
		name, authz  string
		wantStatus   int
		wantCode     string
		wantWWWAuthz string
	}{
		{"tanpa header", "", 401, response.CodeUnauthorized, `Bearer realm="paysim"`},
		{"skema Basic", "Basic dXNlcjpwYXNz", 401, response.CodeUnauthorized, `Bearer realm="paysim"`},
		{"Bearer tanpa token", "Bearer ", 401, response.CodeUnauthorized, `Bearer realm="paysim"`},
		{"hanya kata Bearer", "Bearer", 401, response.CodeUnauthorized, `Bearer realm="paysim"`},
		{"token dengan spasi", "Bearer ok-user ekstra", 401, response.CodeUnauthorized, `Bearer realm="paysim"`},
		{"token tidak valid", "Bearer palsu", 401, response.CodeUnauthorized, `Bearer realm="paysim", error="invalid_token"`},
		{"token kedaluwarsa", "Bearer expired", 401, response.CodeAccessTokenExpired, `Bearer realm="paysim", error="invalid_token"`},
		{"role di luar daftar", "Bearer ok-alien", 401, response.CodeUnauthorized, `Bearer realm="paysim", error="invalid_token"`},
		{"valid", "Bearer ok-user", 200, "", ""},
		{"skema huruf kecil (RFC 7235)", "bearer ok-user", 200, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := get(r, "/me", tc.authz)
			if w.Code != tc.wantStatus || errCode(w) != tc.wantCode {
				t.Fatalf("got %d %q; want %d %q (body=%s)", w.Code, errCode(w), tc.wantStatus, tc.wantCode, w.Body)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != tc.wantWWWAuthz {
				t.Fatalf("WWW-Authenticate = %q; want %q", got, tc.wantWWWAuthz)
			}
		})
	}
}

func TestAuth_SetsPrincipal(t *testing.T) {
	w := get(newProtectedRouter(), "/me", "Bearer ok-merchant")
	var body struct {
		OK     bool        `json:"ok"`
		UserID uuid.UUID   `json:"user_id"`
		Role   domain.Role `json:"role"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if !body.OK || body.UserID != testUserID || body.Role != domain.RoleMerchant {
		t.Fatalf("principal = %+v", body)
	}
}

func TestRequireRole(t *testing.T) {
	r := newProtectedRouter()
	cases := []struct {
		path, token string
		want        int
	}{
		{"/merchant-only", "ok-merchant", 200},
		{"/merchant-only", "ok-user", 403},
		{"/merchant-only", "ok-admin", 403}, // admin TIDAK otomatis boleh semua — role eksplisit
		{"/staff", "ok-merchant", 200},
		{"/staff", "ok-admin", 200},
		{"/staff", "ok-user", 403},
		{"/merchant-only", "palsu", 401}, // Auth menolak lebih dulu, bukan 403
	}
	for _, tc := range cases {
		t.Run(tc.path+"/"+tc.token, func(t *testing.T) {
			w := get(r, tc.path, "Bearer "+tc.token)
			if w.Code != tc.want {
				t.Fatalf("status = %d; want %d (body=%s)", w.Code, tc.want, w.Body)
			}
			if tc.want == 403 && errCode(w) != response.CodeForbidden {
				t.Fatalf("code = %q; want FORBIDDEN", errCode(w))
			}
		})
	}
}

// Fail closed: RequireRole tanpa Auth = bug wiring → 500, bukan meloloskan request.
func TestRequireRole_WithoutAuthFailsClosed(t *testing.T) {
	w := get(newProtectedRouter(), "/misconfigured", "Bearer ok-admin")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d; want 500", w.Code)
	}
}

func TestRequireRole_PanicsWithoutRoles(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("RequireRole() tanpa role harus panic")
		}
	}()
	RequireRole()
}

func TestPrincipalFrom_IgnoresForeignValue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(principalKey, "bukan principal")
	if _, ok := PrincipalFrom(c); ok {
		t.Fatal("nilai bertipe lain tidak boleh dianggap principal")
	}
}
