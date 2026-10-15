package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/usecase/auth"
)

type cookieEffect int

const (
	cookieUntouched cookieEffect = iota // tidak ada Set-Cookie sama sekali
	cookieSet                           // cookie refresh baru
	cookieCleared                       // cookie dihapus (Max-Age=0)
)

// TestRefreshCookie_Matrix mengunci perilaku cookie di SEMUA endpoint yang menyentuhnya,
// untuk Secure on (staging/production) & off (development):
//   - set & hapus selalu membawa atribut keamanan yang sama (HttpOnly, SameSite=Strict,
//     Path=/api/auth, Secure sesuai env) — atribut yang beda membuat browser menganggapnya
//     cookie lain sehingga penghapusan gagal diam-diam;
//   - gagal sementara (5xx) TIDAK menyentuh cookie.
func TestRefreshCookie_Matrix(t *testing.T) {
	tok, _, _ := testTokens.Issue(uuid.Must(uuid.NewV7()), "user")
	dbDown := errors.New("db down")

	cases := []struct {
		name, method, path string
		bearer             bool
		svc                *fakeAuthService
		want               cookieEffect
	}{
		{"login sukses", "POST", "/api/auth/login", false, &fakeAuthService{}, cookieSet},
		{"login 500", "POST", "/api/auth/login", false, &fakeAuthService{err: dbDown}, cookieUntouched},
		{"login 401", "POST", "/api/auth/login", false, &fakeAuthService{err: auth.ErrInvalidCredentials}, cookieUntouched},
		{"refresh sukses", "POST", "/api/auth/refresh", false, &fakeAuthService{}, cookieSet},
		{"refresh sesi mati", "POST", "/api/auth/refresh", false, &fakeAuthService{err: auth.ErrRefreshTokenInvalid}, cookieCleared},
		{"refresh 500", "POST", "/api/auth/refresh", false, &fakeAuthService{err: dbDown}, cookieUntouched},
		{"refresh 503", "POST", "/api/auth/refresh", false, &fakeAuthService{err: context.DeadlineExceeded}, cookieUntouched},
		{"logout sukses", "POST", "/api/auth/logout", false, &fakeAuthService{}, cookieCleared},
		{"logout 500", "POST", "/api/auth/logout", false, &fakeAuthService{logoutErr: dbDown}, cookieUntouched},
		{"logout-all sukses", "POST", "/api/auth/logout-all", true, &fakeAuthService{}, cookieCleared},
		{"logout-all 500", "POST", "/api/auth/logout-all", true, &fakeAuthService{logoutErr: dbDown}, cookieUntouched},
	}
	for _, secure := range []bool{true, false} {
		for _, tc := range cases {
			name := tc.name + map[bool]string{true: "/secure", false: "/dev"}[secure]
			t.Run(name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"email":"a@b.id","password":"rahasia123"}`))
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "prt_lama"})
				if tc.bearer {
					req.Header.Set("Authorization", "Bearer "+tok)
				}
				w := httptest.NewRecorder()
				newAuthTestRouterWithCookie(tc.svc, CookieConfig{Secure: secure}).ServeHTTP(w, req)

				cookies := w.Result().Cookies()
				if tc.want == cookieUntouched {
					if len(cookies) != 0 {
						t.Fatalf("cookie tidak boleh disentuh (status %d): %+v", w.Code, cookies)
					}
					return
				}
				if len(cookies) != 1 {
					t.Fatalf("jumlah Set-Cookie = %d; want 1 (status %d)", len(cookies), w.Code)
				}
				ck := cookies[0]
				if ck.Name != refreshCookieName || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode ||
					ck.Path != "/api/auth" || ck.Secure != secure {
					t.Fatalf("atribut keamanan salah: %+v", ck)
				}
				switch tc.want {
				case cookieSet:
					if ck.Value == "" || ck.MaxAge <= 0 {
						t.Fatalf("cookie set harus berisi token & MaxAge > 0: %+v", ck)
					}
				case cookieCleared:
					if ck.Value != "" || ck.MaxAge >= 0 {
						t.Fatalf("cookie hapus harus kosong & Max-Age=0: %+v", ck)
					}
				}
			})
		}
	}
}
