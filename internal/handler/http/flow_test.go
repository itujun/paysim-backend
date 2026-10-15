package http

import (
	"net/http"
	"testing"
)

// Alur lengkap auth lewat HTTPS asli: register → login → /me → refresh → logout.
// Setiap langkah memeriksa status, body, DAN efek ke cookie jar (perilaku browser).
func TestAuthFlow_EndToEnd(t *testing.T) {
	app := newTestApp(t)
	c := app.newClient(t)
	creds := map[string]string{"email": "budi@mail.com", "password": "rahasia123"}

	step := func(name string, got apiResponse, want int) apiResponse {
		t.Helper()
		if got.status != want {
			t.Fatalf("%s: status = %d; want %d (body=%v)", name, got.status, want, got.body)
		}
		return got
	}

	step("register", c.do(http.MethodPost, "/api/auth/register", creds, false), http.StatusCreated)
	step("register ulang", c.do(http.MethodPost, "/api/auth/register", creds, false), http.StatusConflict)

	login := step("login", c.do(http.MethodPost, "/api/auth/login", creds, false), http.StatusOK)
	if _, leaked := login.body["refresh_token"]; leaked {
		t.Fatal("refresh token tidak boleh ada di body")
	}
	firstAccess, firstRefresh := c.access, c.refreshCookie("/api/auth/refresh")
	if firstRefresh == "" {
		t.Fatal("jar harus menyimpan cookie refresh untuk /api/auth/*")
	}
	// Path=/api/auth: cookie TIDAK ikut ke endpoint lain (mis. wallet di Fase 1 berikutnya).
	if c.refreshCookie("/api/wallet/balance") != "" {
		t.Fatal("cookie refresh tidak boleh terkirim ke luar /api/auth")
	}

	me := step("me", c.do(http.MethodGet, "/api/auth/me", nil, true), http.StatusOK)
	if me.body["email"] != "budi@mail.com" || me.body["role"] != "user" {
		t.Fatalf("me body = %v", me.body)
	}

	// Wallet yang dibuat register adalah wallet yang dibaca endpoint saldo (store bersama).
	bal := step("balance", c.do(http.MethodGet, "/api/wallet/balance", nil, true), http.StatusOK)
	if d, _ := bal.body["data"].(map[string]any); d["balance"] != "0.00" {
		t.Fatalf("balance body = %v; want saldo awal \"0.00\"", bal.body)
	}

	step("refresh", c.do(http.MethodPost, "/api/auth/refresh", nil, false), http.StatusOK)
	if c.access == firstAccess || c.refreshCookie("/api/auth/refresh") == firstRefresh {
		t.Fatal("refresh harus mengganti access token dan cookie refresh")
	}
	step("me dengan token baru", c.do(http.MethodGet, "/api/auth/me", nil, true), http.StatusOK)

	step("logout", c.do(http.MethodPost, "/api/auth/logout", nil, false), http.StatusNoContent)
	if c.refreshCookie("/api/auth/refresh") != "" {
		t.Fatal("logout harus membuat jar menghapus cookie refresh (Max-Age=0)")
	}
	if got := step("refresh setelah logout", c.do(http.MethodPost, "/api/auth/refresh", nil, false), http.StatusUnauthorized); got.errCode() != "TOKEN_INVALID" {
		t.Fatalf("tanpa cookie → TOKEN_INVALID, dapat %s", got.errCode())
	}

	// Test dokumentasi: access token stateless TETAP berlaku setelah logout sampai kedaluwarsa
	// (≤ 15 menit). Jika suatu saat ada denylist jti, test ini harus diubah dengan sadar.
	step("me setelah logout (JWT stateless)", c.do(http.MethodGet, "/api/auth/me", nil, true), http.StatusOK)

	// Semua token di sesi itu sudah dicabut di "database".
	for _, tok := range app.refresh.Tokens() {
		if !tok.Revoked {
			t.Fatalf("token %s belum dicabut setelah logout", tok.ID)
		}
	}
}

// Pencurian token: penyerang memakai salinan cookie lama setelah pemilik merotasinya.
func TestAuthFlow_StolenRefreshTokenKillsSession(t *testing.T) {
	app := newTestApp(t)
	owner := app.newClient(t)
	creds := map[string]string{"email": "budi@mail.com", "password": "rahasia123"}
	owner.do(http.MethodPost, "/api/auth/register", creds, false)
	owner.do(http.MethodPost, "/api/auth/login", creds, false)
	stolen := owner.refreshCookie("/api/auth/refresh")

	if r := owner.do(http.MethodPost, "/api/auth/refresh", nil, false); r.status != http.StatusOK {
		t.Fatalf("rotasi pemilik: %d", r.status)
	}

	attacker := app.newClient(t)
	u := mustParseURL(t, attacker.base+"/api/auth")
	attacker.http.Jar.SetCookies(u, []*http.Cookie{{Name: refreshCookieName, Value: stolen, Path: "/api/auth"}})
	if r := attacker.do(http.MethodPost, "/api/auth/refresh", nil, false); r.status != http.StatusUnauthorized || r.errCode() != "TOKEN_REUSED" {
		t.Fatalf("penyerang: %d %s; want 401 TOKEN_REUSED", r.status, r.errCode())
	}
	// Sesi pemilik ikut dicabut → harus login ulang (pencuri tidak tahu password).
	if r := owner.do(http.MethodPost, "/api/auth/refresh", nil, false); r.status != http.StatusUnauthorized {
		t.Fatalf("sesi pemilik harus ikut mati: %d", r.status)
	}
}
