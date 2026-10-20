package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap/zapcore"

	"github.com/itujun/paysim-backend/internal/domain"
)

func (a *testApp) seedAdmin(t *testing.T) string {
	t.Helper()
	u := domain.User{Email: "ops-" + uuid.NewString()[:8] + "@mail.com", PasswordHash: "x"}
	if err := a.users.CreateAdmin(context.Background(), &u); err != nil {
		t.Fatal(err)
	}
	tok, _, _ := a.tokens.Issue(u.ID, string(domain.RoleAdmin))
	return tok
}

func patchStatus(t *testing.T, h http.Handler, tok, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/admin/users/"+id+"/status", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAdminListAccounts(t *testing.T) {
	app := newTestApp(t)
	adminTok := app.seedAdmin(t)
	app.seedFunded(t, "budi@mail.com", 12_345_67)
	app.seedMerchant(t)

	w := getAuthed(t, app.router, "/api/admin/users?q=budi", adminTok)
	var b struct {
		Data []struct {
			Email    string `json:"email"`
			Role     string `json:"role"`
			IsActive bool   `json:"is_active"`
			Wallet   *struct {
				Balance string `json:"balance"`
			} `json:"wallet"`
			Merchant *struct{} `json:"merchant"`
		} `json:"data"`
		Meta struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"meta"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Data) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d := b.Data[0]; d.Email != "budi@mail.com" || d.Role != "user" || !d.IsActive || d.Wallet == nil || d.Wallet.Balance != "12345.67" || d.Merchant != nil {
		t.Errorf("akun = %+v", d)
	}
	if !strings.Contains(getAuthed(t, app.router, "/api/admin/users?role=merchant", adminTok).Body.String(), `"business_name":"Toko"`) {
		t.Error("filter role merchant tanpa ringkasan merchant")
	}
	for _, q := range []string{"role=root", "limit=0", "limit=x", "cursor=rusak"} {
		if w := getAuthed(t, app.router, "/api/admin/users?"+q, adminTok); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}

func TestAdminSetUserStatus(t *testing.T) {
	app := newTestApp(t)
	adminTok := app.seedAdmin(t)
	c := app.newClient(t)
	// User sungguhan login (punya refresh cookie) lalu dinonaktifkan admin.
	if r := c.do(http.MethodPost, "/api/auth/register", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusCreated {
		t.Fatal(r.status)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusOK {
		t.Fatal(r.status)
	}
	u, _ := app.users.GetByEmail(context.Background(), "budi@mail.com")

	w := patchStatus(t, app.router, adminTok, u.ID.String(), `{"is_active":false}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"is_active":false`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if r := c.do(http.MethodPost, "/api/auth/refresh", nil, false); r.status != http.StatusUnauthorized {
		t.Errorf("refresh setelah dinonaktifkan: %d; want 401 (sesi dicabut)", r.status)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusForbidden {
		t.Errorf("login akun nonaktif: %d; want 403", r.status)
	}
	if w := patchStatus(t, app.router, adminTok, u.ID.String(), `{"is_active":true}`); w.Code != http.StatusOK {
		t.Fatalf("aktifkan: %d", w.Code)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusOK {
		t.Errorf("login setelah diaktifkan: %d", r.status)
	}

	other := domain.User{Email: "ops2@mail.com", PasswordHash: "x"}
	_ = app.users.CreateAdmin(context.Background(), &other)
	cases := []struct {
		name, id, body string
		status         int
		code           string
	}{
		{"admin dilindungi", other.ID.String(), `{"is_active":false}`, http.StatusUnprocessableEntity, "ADMIN_ACCOUNT_PROTECTED"},
		{"tidak ada", uuid.NewString(), `{"is_active":false}`, http.StatusNotFound, "USER_NOT_FOUND"},
		{"tanpa is_active", u.ID.String(), `{}`, http.StatusBadRequest, "VALIDATION_ERROR"},
		{"id bukan UUID", "abc", `{"is_active":false}`, http.StatusBadRequest, "VALIDATION_ERROR"},
	}
	for _, tc := range cases {
		if w := patchStatus(t, app.router, adminTok, tc.id, tc.body); w.Code != tc.status || errorCode(t, w) != tc.code {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// Jejak audit.
	// Level INFO: tetap tercatat di production (LOG_LEVEL=info).
	if n := app.logs.FilterMessage("admin mengubah status akun").FilterLevelExact(zapcore.InfoLevel).Len(); n != 2 {
		t.Errorf("log audit = %d; want 2", n)
	}
}
