package http

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

const simulatePath = "/api/wallet/topup/simulated"

// postSimulate mengirim dengan Idempotency-Key baru (satu aksi = satu key). Untuk retry dengan key
// tertentu pakai postSimulateKey.
func postSimulate(t *testing.T, h http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postSimulateKey(t, h, token, uuid.NewString(), body)
}

func postSimulateKey(t *testing.T, h http.Handler, token, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, simulatePath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set(middleware.HeaderIdempotencyKey, key)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSimulateTopupHandler_Success(t *testing.T) {
	app := newTestApp(t)
	_, w, tok := app.seedFunded(t, "budi@mail.com", 0)

	r := postSimulate(t, app.router, tok, `{"amount":"50000"}`)
	if r.Code != http.StatusCreated || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d cache=%q body=%s", r.Code, r.Header().Get("Cache-Control"), r.Body)
	}
	d := decodeData(t, r)
	for k, v := range map[string]any{"amount": "50000.00", "status": "success", "source": "simulated", "currency": "IDR"} {
		if d[k] != v {
			t.Errorf("data[%s] = %#v; want %#v", k, d[k], v)
		}
	}
	settled, err := time.Parse(time.RFC3339Nano, fmt.Sprint(d["settled_at"]))
	if err != nil || settled.Location() != time.UTC {
		t.Errorf("settled_at = %v; want RFC3339 UTC", d["settled_at"])
	}
	// DTO yang sama dengan GET /topups/:id: field persis sama, tanpa snap_token/redirect_url.
	g := decodeData(t, getTopup(t, app.router, tok, d["topup_id"].(string)))
	if fmt.Sprint(g) != fmt.Sprint(d) {
		t.Errorf("GET /topups/:id = %v; want identik dengan respons simulasi %v", g, d)
	}
	if got := app.balanceOf(t, w); got != 50_000_00 {
		t.Errorf("saldo = %s; want 50000.00", got)
	}
	if app.gateway.calls != 0 {
		t.Error("simulasi memanggil gateway")
	}
}

// Wallet selalu milik pemilik token: field asing di body diabaikan.
func TestSimulateTopupHandler_IgnoresForeignFields(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 0)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)

	r := postSimulate(t, app.router, tok, `{"amount":"50000","wallet_id":"`+ani.ID.String()+`","status":"failed","source":"midtrans"}`)
	if r.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", r.Code, r.Body)
	}
	if d := decodeData(t, r); d["source"] != "simulated" || d["status"] != "success" {
		t.Errorf("data = %v", d)
	}
	if app.balanceOf(t, budi) != 50_000_00 || app.balanceOf(t, ani) != 0 {
		t.Errorf("saldo budi=%s ani=%s; want 50000.00 / 0", app.balanceOf(t, budi), app.balanceOf(t, ani))
	}
}

func TestSimulateTopupHandler_Errors(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 0)
	inactive, _, inactiveTok := app.seedFunded(t, "ani@mail.com", 0)
	app.ledger.SetOwnerActive(inactive.ID, false)
	_, _, richTok := app.seedFunded(t, "kaya@mail.com", domain.MaxMoney-10_000_00)

	for _, tc := range []struct {
		name, token, body string
		status            int
		code              string
	}{
		{"tanpa token", "", `{"amount":"50000"}`, http.StatusUnauthorized, response.CodeUnauthorized},
		{"number JSON", tok, `{"amount":50000}`, http.StatusBadRequest, response.CodeValidation},
		{"ada sen", tok, `{"amount":"50000.50"}`, http.StatusBadRequest, response.CodeValidation},
		{"di bawah minimum", tok, `{"amount":"9999"}`, http.StatusBadRequest, response.CodeValidation},
		{"di atas maksimum", tok, `{"amount":"10000001"}`, http.StatusBadRequest, response.CodeValidation},
		{"nol", tok, `{"amount":"0"}`, http.StatusBadRequest, response.CodeValidation},
		{"akun nonaktif", inactiveTok, `{"amount":"50000"}`, http.StatusForbidden, response.CodeAccountInactive},
		// Aksi user langsung → 422 (beda dengan webhook yang membalas 200).
		{"overflow", richTok, `{"amount":"50000"}`, http.StatusUnprocessableEntity, response.CodeBalanceLimitExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := postSimulate(t, app.router, tc.token, tc.body)
			if r.Code != tc.status || errorCode(t, r) != tc.code {
				t.Errorf("status=%d code=%s; want %d %s (body=%s)", r.Code, errorCode(t, r), tc.status, tc.code, r.Body)
			}
		})
	}
	if n := len(app.ledger.Topups().All()); n != 0 {
		t.Errorf("baris topups = %d; want 0 (semua ditolak / rollback)", n)
	}
}

func TestSimulateTopupHandler_FlagOff(t *testing.T) {
	app := newTestAppWith(t, appOptions{simulatedTopup: false})
	_, w, tok := app.seedFunded(t, "budi@mail.com", 0)
	r := postSimulate(t, app.router, tok, `{"amount":"50000"}`)
	if r.Code != http.StatusNotFound || errorCode(t, r) != response.CodeNotFound {
		t.Fatalf("status=%d code=%s; want 404 NOT_FOUND (route tidak didaftarkan)", r.Code, errorCode(t, r))
	}
	if app.balanceOf(t, w) != 0 {
		t.Error("saldo berubah saat flag mati")
	}
}

// Integrasi: top-up simulasi bisa dipantau lewat GET /topups/:id, dan tetap anti-IDOR.
func TestSimulateTopupHandler_GetByOtherUserIs404(t *testing.T) {
	app := newTestApp(t)
	_, _, budiTok := app.seedFunded(t, "budi@mail.com", 0)
	_, _, aniTok := app.seedFunded(t, "ani@mail.com", 0)
	id := decodeData(t, postSimulate(t, app.router, budiTok, `{"amount":"50000"}`))["topup_id"].(string)

	foreign := getTopup(t, app.router, aniTok, id)
	missing := getTopup(t, app.router, aniTok, "01a14199-0000-7000-8000-000000000000")
	if foreign.Code != http.StatusNotFound || foreign.Body.String() != missing.Body.String() {
		t.Errorf("milik orang lain: %d %s; tidak ada: %d %s — harus identik 404", foreign.Code, foreign.Body, missing.Code, missing.Body)
	}
}
