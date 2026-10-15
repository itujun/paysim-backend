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
)

type fakeAuthService struct {
	err     error
	gotUser auth.RegisterUserInput
	gotMer  auth.RegisterMerchantInput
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

func newAuthTestRouter(svc AuthService) http.Handler {
	return NewRouter(RouterDeps{Logger: zap.NewNop(), Health: NewHealthHandler(nil), Auth: NewAuthHandler(svc)})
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
	if got.APIKey != "psk_sb_plaintext" || got.Merchant.Balance != "0.00" || got.User.Role != domain.RoleMerchant {
		t.Errorf("body = %+v", got)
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
		{"validasi usecase", "/api/auth/register", validUser, &auth.ValidationError{Field: "password", Message: "lemah"}, 400, response.CodeValidation},
		{"email duplikat", "/api/auth/register", validUser, domain.ErrEmailAlreadyExists, 409, response.CodeEmailAlreadyExists},
		{"error internal", "/api/auth/register", validUser, errors.New("db down"), 500, response.CodeInternal},
		{"client batal", "/api/auth/register", validUser, context.Canceled, 499, response.CodeClientClosed},
		{"antrean hashing lewat deadline", "/api/auth/register", validUser, fmt.Errorf("hash: %w", context.DeadlineExceeded), 503, response.CodeUnavailable},
		{"merchant client batal", "/api/auth/register/merchant", validUser, context.Canceled, 499, response.CodeClientClosed},
		{"merchant email duplikat", "/api/auth/register/merchant", validUser, domain.ErrEmailAlreadyExists, 409, response.CodeEmailAlreadyExists},
		{"merchant validasi", "/api/auth/register/merchant", validUser, &auth.ValidationError{Field: "callback_url", Message: "x"}, 400, response.CodeValidation},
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
