package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/usecase/auth"
	"github.com/itujun/paysim-backend/pkg/accesstoken"
)

type fakeAuthService struct {
	err        error
	meErr      error
	gotMeID    uuid.UUID
	logoutErr  error
	gotLogout  *string
	gotAllID   uuid.UUID
	gotUser    auth.RegisterUserInput
	gotMer     auth.RegisterMerchantInput
	gotLogin   auth.LoginInput
	gotRefresh *string // nil = Refresh tidak dipanggil
}

var testUser = &domain.User{
	ID: uuid.Must(uuid.NewV7()), Email: "budi@mail.com", PasswordHash: "$argon2id$RAHASIA",
	Role: domain.RoleUser, IsActive: true, CreatedAt: time.Date(2026, 10, 15, 16, 0, 0, 0, time.FixedZone("WIB", 7*3600)),
}

func (f *fakeAuthService) RegisterUser(_ context.Context, in auth.RegisterUserInput) (*domain.User, error) {
	f.gotUser = in
	return testUser, f.err
}

func (f *fakeAuthService) RegisterMerchant(_ context.Context, in auth.RegisterMerchantInput) (*auth.RegisterMerchantResult, error) {
	f.gotMer = in
	if f.err != nil {
		return nil, f.err
	}
	u := *testUser
	u.Role = domain.RoleMerchant
	return &auth.RegisterMerchantResult{
		User:     &u,
		Merchant: &domain.Merchant{ID: uuid.Must(uuid.NewV7()), UserID: u.ID, BusinessName: "Toko", CallbackURL: "https://t.id/cb", APIKeyHash: "HASH_RAHASIA", Balance: 0},
		APIKey:   "psk_sb_plaintext",
	}, nil
}

func (f *fakeAuthService) Login(_ context.Context, in auth.LoginInput) (*auth.Session, error) {
	f.gotLogin = in
	if f.err != nil {
		return nil, f.err
	}
	now := time.Now()
	return &auth.Session{
		User:             testUser,
		AccessToken:      "jwt.access.token",
		AccessExpiresAt:  now.Add(15 * time.Minute),
		RefreshToken:     "prt_refresh_plaintext",
		RefreshExpiresAt: now.Add(7 * 24 * time.Hour),
	}, nil
}

func (f *fakeAuthService) Refresh(ctx context.Context, token string) (*auth.Session, error) {
	f.gotRefresh = &token
	return f.Login(ctx, auth.LoginInput{})
}

func (f *fakeAuthService) CurrentUser(_ context.Context, id uuid.UUID) (*domain.User, error) {
	f.gotMeID = id
	if f.meErr != nil {
		return nil, f.meErr
	}
	u := *testUser
	u.ID = id
	return &u, nil
}

func (f *fakeAuthService) Logout(_ context.Context, token string) error {
	f.gotLogout = &token
	return f.logoutErr
}

func (f *fakeAuthService) LogoutAll(_ context.Context, id uuid.UUID) error {
	f.gotAllID = id
	return f.logoutErr
}

// testTokens: manager asli agar alur token di test handler identik dengan production.
var testTokens = accesstoken.NewManager("0123456789abcdef0123456789abcdef", "paysim", 15*time.Minute)

func newAuthTestRouter(svc AuthService) http.Handler {
	return newAuthTestRouterWithCookie(svc, CookieConfig{Secure: true})
}

func newAuthTestRouterWithCookie(svc AuthService, cc CookieConfig) http.Handler {
	return NewRouter(RouterDeps{Logger: zap.NewNop(), Health: NewHealthHandler(nil), Auth: NewAuthHandler(svc, cc), Tokens: testTokens})
}

func postJSON(t *testing.T, r http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var env response.ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("body bukan error envelope: %s", w.Body)
	}
	return env.Error.Code
}

func TestRegisterUserHandler_Created(t *testing.T) {
	svc := &fakeAuthService{}
	w := postJSON(t, newAuthTestRouter(svc), "/api/auth/register", `{"email":"budi@mail.com","password":"rahasia123"}`)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.gotUser.Email != "budi@mail.com" || svc.gotUser.Password != "rahasia123" {
		t.Errorf("input tidak diteruskan: %+v", svc.gotUser)
	}
	var got map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["email"] != "budi@mail.com" || got["role"] != "user" || got["id"] != testUser.ID.String() {
		t.Errorf("body = %v", got)
	}
	if got["created_at"] != "2026-10-15T09:00:00Z" {
		t.Errorf("created_at harus UTC: %v", got["created_at"])
	}
	if strings.Contains(w.Body.String(), "RAHASIA") || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("password hash bocor ke response: %s", w.Body)
	}
}

func TestRegisterMerchantHandler_Created(t *testing.T) {
	svc := &fakeAuthService{}
	w := postJSON(t, newAuthTestRouter(svc), "/api/auth/register/merchant",
		`{"email":"t@mail.com","password":"rahasia123","business_name":"Toko","callback_url":"https://t.id/cb"}`)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.gotMer.BusinessName != "Toko" || svc.gotMer.CallbackURL != "https://t.id/cb" {
		t.Errorf("input tidak diteruskan: %+v", svc.gotMer)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q; want no-store", cc)
	}
	var got registerMerchantResponse
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.APIKey != "psk_sb_plaintext" || got.User.Role != domain.RoleMerchant {
		t.Errorf("body = %+v", got)
	}
	if !strings.Contains(w.Body.String(), `"balance":"0.00"`) { // string desimal, bukan number
		t.Errorf("balance merchant bukan string desimal: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "HASH_RAHASIA") {
		t.Fatal("api_key_hash bocor ke response")
	}
}

func TestRegisterHandler_Errors(t *testing.T) {
	validUser := `{"email":"budi@mail.com","password":"rahasia123"}`
	cases := []struct {
		name     string
		path     string
		body     string
		svcErr   error
		wantCode int
		wantErr  string
	}{
		{"JSON rusak", "/api/auth/register", `{"email":`, nil, 400, response.CodeBadRequest},
		{"body kosong", "/api/auth/register", ``, nil, 400, response.CodeBadRequest},
		{"tipe field salah", "/api/auth/register", `{"email":123}`, nil, 400, response.CodeBadRequest},
		{"body > 64 KiB", "/api/auth/register", `{"email":"` + strings.Repeat("a", 70<<10) + `"}`, nil, 400, response.CodeBadRequest},
		{"validasi usecase", "/api/auth/register", validUser, &domain.ValidationError{Field: "password", Message: "lemah"}, 400, response.CodeValidation},
		{"email duplikat", "/api/auth/register", validUser, domain.ErrEmailAlreadyExists, 409, response.CodeEmailAlreadyExists},
		{"error internal", "/api/auth/register", validUser, errors.New("db down"), 500, response.CodeInternal},
		{"client batal", "/api/auth/register", validUser, context.Canceled, 499, response.CodeClientClosed},
		{"antrean hashing lewat deadline", "/api/auth/register", validUser, fmt.Errorf("hash: %w", context.DeadlineExceeded), 503, response.CodeUnavailable},
		{"merchant client batal", "/api/auth/register/merchant", validUser, context.Canceled, 499, response.CodeClientClosed},
		{"login kredensial salah", "/api/auth/login", validUser, auth.ErrInvalidCredentials, 401, response.CodeInvalidCredentials},
		{"login akun nonaktif", "/api/auth/login", validUser, domain.ErrAccountInactive, 403, response.CodeAccountInactive},
		{"login field kosong", "/api/auth/login", validUser, &domain.ValidationError{Field: "credentials", Message: "x"}, 400, response.CodeValidation},
		{"login JSON rusak", "/api/auth/login", `{`, nil, 400, response.CodeBadRequest},
		{"login antrean hashing lewat deadline", "/api/auth/login", validUser, context.DeadlineExceeded, 503, response.CodeUnavailable},
		{"merchant email duplikat", "/api/auth/register/merchant", validUser, domain.ErrEmailAlreadyExists, 409, response.CodeEmailAlreadyExists},
		{"merchant validasi", "/api/auth/register/merchant", validUser, &domain.ValidationError{Field: "callback_url", Message: "x"}, 400, response.CodeValidation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postJSON(t, newAuthTestRouter(&fakeAuthService{err: tc.svcErr}), tc.path, tc.body)
			if w.Code != tc.wantCode || errorCode(t, w) != tc.wantErr {
				t.Fatalf("got %d %s; want %d %s (body=%s)", w.Code, errorCode(t, w), tc.wantCode, tc.wantErr, w.Body)
			}
		})
	}
}

func TestRegisterHandler_InternalErrorNotLeaked(t *testing.T) {
	w := postJSON(t, newAuthTestRouter(&fakeAuthService{err: errors.New("pq: password authentication failed for user paysim")}),
		"/api/auth/register", `{"email":"a@b.id","password":"rahasia123"}`)
	if strings.Contains(w.Body.String(), "paysim") {
		t.Fatalf("detail error internal bocor: %s", w.Body)
	}
}

func TestRegisterHandler_DeadlineSetsRetryAfter(t *testing.T) {
	w := postJSON(t, newAuthTestRouter(&fakeAuthService{err: context.DeadlineExceeded}),
		"/api/auth/register", `{"email":"a@b.id","password":"rahasia123"}`)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("status=%d Retry-After=%q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestLoginHandler_Success(t *testing.T) {
	svc := &fakeAuthService{}
	w := postJSON(t, newAuthTestRouter(svc), "/api/auth/login", `{"email":"budi@mail.com","password":"rahasia123"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.gotLogin.Email != "budi@mail.com" || svc.gotLogin.Password != "rahasia123" {
		t.Errorf("input tidak diteruskan: %+v", svc.gotLogin)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("response berisi token wajib Cache-Control: no-store")
	}

	var body sessionResponse
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.AccessToken != "jwt.access.token" || body.TokenType != "Bearer" || body.User.ID != testUser.ID {
		t.Errorf("body = %+v", body)
	}
	if body.ExpiresIn < 899 || body.ExpiresIn > 900 {
		t.Errorf("expires_in = %d; want ~900", body.ExpiresIn)
	}
	if strings.Contains(w.Body.String(), "prt_refresh_plaintext") {
		t.Fatal("refresh token tidak boleh ada di body — hanya di cookie httpOnly")
	}
}

func TestLoginHandler_RefreshCookieAttributes(t *testing.T) {
	for _, secure := range []bool{true, false} {
		w := postJSON(t, newAuthTestRouterWithCookie(&fakeAuthService{}, CookieConfig{Secure: secure}),
			"/api/auth/login", `{"email":"budi@mail.com","password":"rahasia123"}`)

		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("jumlah cookie = %d; want 1", len(cookies))
		}
		ck := cookies[0]
		if ck.Name != refreshCookieName || ck.Value != "prt_refresh_plaintext" {
			t.Errorf("cookie = %s=%s", ck.Name, ck.Value)
		}
		if !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api/auth" || ck.Secure != secure {
			t.Errorf("atribut cookie salah (secure=%v): %+v", secure, ck)
		}
		if ck.MaxAge < 7*24*3600-5 || ck.MaxAge > 7*24*3600 {
			t.Errorf("MaxAge = %d; want ~7 hari", ck.MaxAge)
		}
	}
}

func TestLoginHandler_FailureSetsNoCookie(t *testing.T) {
	w := postJSON(t, newAuthTestRouter(&fakeAuthService{err: auth.ErrInvalidCredentials}),
		"/api/auth/login", `{"email":"budi@mail.com","password":"salah"}`)
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("login gagal tidak boleh menyetel cookie")
	}
}

func postRefresh(t *testing.T, r http.Handler, cookieValue string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	if cookieValue != "" {
		req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: cookieValue})
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRefreshHandler_Success(t *testing.T) {
	svc := &fakeAuthService{}
	w := postRefresh(t, newAuthTestRouter(svc), "prt_lama")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.gotRefresh == nil || *svc.gotRefresh != "prt_lama" {
		t.Fatalf("token dari cookie tidak diteruskan: %v", svc.gotRefresh)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != "prt_refresh_plaintext" || cookies[0].MaxAge <= 0 {
		t.Fatalf("cookie baru tidak disetel: %+v", cookies)
	}
	var body sessionResponse
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.AccessToken == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("body/header salah: %+v", body)
	}
}

func TestRefreshHandler_MissingCookieDelegatesEmptyToken(t *testing.T) {
	svc := &fakeAuthService{err: auth.ErrRefreshTokenInvalid}
	w := postRefresh(t, newAuthTestRouter(svc), "")
	if svc.gotRefresh == nil || *svc.gotRefresh != "" || w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d got=%v", w.Code, svc.gotRefresh)
	}
}

func TestRefreshHandler_Errors(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantStatus  int
		wantCode    string
		clearCookie bool
	}{
		{"token tidak dikenal", auth.ErrRefreshTokenInvalid, 401, response.CodeTokenInvalid, true},
		{"token kedaluwarsa", domain.ErrRefreshTokenExpired, 401, response.CodeTokenExpired, true},
		{"token dipakai ulang", domain.ErrRefreshTokenReused, 401, response.CodeTokenReused, true},
		{"akun nonaktif", domain.ErrAccountInactive, 403, response.CodeAccountInactive, true},
		// Gangguan sementara: sesi masih sah → cookie JANGAN dihapus, client cukup mencoba lagi.
		{"server sibuk", context.DeadlineExceeded, 503, response.CodeUnavailable, false},
		{"error internal", errors.New("db down"), 500, response.CodeInternal, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postRefresh(t, newAuthTestRouter(&fakeAuthService{err: tc.err}), "prt_x")
			if w.Code != tc.wantStatus || errorCode(t, w) != tc.wantCode {
				t.Fatalf("got %d %s; want %d %s", w.Code, errorCode(t, w), tc.wantStatus, tc.wantCode)
			}
			cookies := w.Result().Cookies()
			cleared := len(cookies) == 1 && cookies[0].MaxAge < 0 && cookies[0].Value == "" && cookies[0].Path == "/api/auth"
			if cleared != tc.clearCookie {
				t.Fatalf("cookie dihapus=%v; want %v (%+v)", cleared, tc.clearCookie, cookies)
			}
		})
	}
}

func getMe(t *testing.T, r http.Handler, authz string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestMeHandler_Success(t *testing.T) {
	svc := &fakeAuthService{}
	uid := uuid.Must(uuid.NewV7())
	tok, _, _ := testTokens.Issue(uid, "merchant")

	w := getMe(t, newAuthTestRouter(svc), "Bearer "+tok)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.gotMeID != uid {
		t.Fatalf("usecase harus dipanggil dengan user ID dari token: %v", svc.gotMeID)
	}
	if strings.Contains(w.Body.String(), "RAHASIA") {
		t.Fatal("password hash bocor")
	}
}

func TestMeHandler_Errors(t *testing.T) {
	tok, _, _ := testTokens.Issue(uuid.Must(uuid.NewV7()), "user")
	other := accesstoken.NewManager("secret-lain-yang-juga-32-byte-xx", "paysim", time.Minute)
	forged, _, _ := other.Issue(uuid.Must(uuid.NewV7()), "admin")

	cases := []struct {
		name, authz string
		meErr       error
		wantStatus  int
		wantCode    string
	}{
		{"tanpa token", "", nil, 401, response.CodeUnauthorized},
		{"token dari secret lain", "Bearer " + forged, nil, 401, response.CodeUnauthorized},
		{"akun sudah dihapus", "Bearer " + tok, domain.ErrNotFound, 401, response.CodeUnauthorized},
		{"akun dinonaktifkan setelah login", "Bearer " + tok, domain.ErrAccountInactive, 403, response.CodeAccountInactive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := getMe(t, newAuthTestRouter(&fakeAuthService{meErr: tc.meErr}), tc.authz)
			if w.Code != tc.wantStatus || errorCode(t, w) != tc.wantCode {
				t.Fatalf("got %d %s; want %d %s", w.Code, errorCode(t, w), tc.wantStatus, tc.wantCode)
			}
		})
	}
}

func isClearedCookie(w *httptest.ResponseRecorder) bool {
	cs := w.Result().Cookies()
	return len(cs) == 1 && cs[0].Name == refreshCookieName && cs[0].MaxAge < 0 && cs[0].Value == "" && cs[0].Path == "/api/auth"
}

func TestLogoutHandler(t *testing.T) {
	cases := []struct {
		name, cookie string
		svcErr       error
		wantStatus   int
		wantCleared  bool
	}{
		{"dengan cookie", "prt_sesi", nil, 204, true},
		{"tanpa cookie (idempoten)", "", nil, 204, true},
		// Gagal di server → sesi belum tercabut → cookie JANGAN dihapus agar klien bisa mengulang.
		{"db gagal", "prt_sesi", errors.New("db down"), 500, false},
		{"server sibuk", "prt_sesi", context.DeadlineExceeded, 503, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeAuthService{logoutErr: tc.svcErr}
			req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: tc.cookie})
			}
			w := httptest.NewRecorder()
			newAuthTestRouter(svc).ServeHTTP(w, req)

			if w.Code != tc.wantStatus || isClearedCookie(w) != tc.wantCleared {
				t.Fatalf("status=%d cleared=%v; want %d %v", w.Code, isClearedCookie(w), tc.wantStatus, tc.wantCleared)
			}
			if svc.gotLogout == nil || *svc.gotLogout != tc.cookie {
				t.Fatalf("token yang diteruskan = %v; want %q", svc.gotLogout, tc.cookie)
			}
			if tc.wantStatus == 204 && w.Body.Len() != 0 {
				t.Fatalf("204 tidak boleh punya body: %s", w.Body)
			}
		})
	}
}

func TestLogoutAllHandler(t *testing.T) {
	uid := uuid.Must(uuid.NewV7())
	tok, _, _ := testTokens.Issue(uid, "user")
	post := func(svc *fakeAuthService, authz string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/logout-all", nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		w := httptest.NewRecorder()
		newAuthTestRouter(svc).ServeHTTP(w, req)
		return w
	}

	svc := &fakeAuthService{}
	if w := post(svc, "Bearer "+tok); w.Code != 204 || !isClearedCookie(w) || svc.gotAllID != uid {
		t.Fatalf("sukses: status=%d cleared=%v id=%v", w.Code, isClearedCookie(w), svc.gotAllID)
	}

	svc = &fakeAuthService{}
	if w := post(svc, ""); w.Code != 401 || svc.gotAllID != uuid.Nil {
		t.Fatalf("tanpa token harus 401 dan usecase tidak dipanggil: status=%d", w.Code)
	}

	if w := post(&fakeAuthService{logoutErr: errors.New("db down")}, "Bearer "+tok); w.Code != 500 || isClearedCookie(w) {
		t.Fatalf("gagal: status=%d cleared=%v", w.Code, isClearedCookie(w))
	}
}
