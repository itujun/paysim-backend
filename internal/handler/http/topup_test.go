package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/external/midtrans"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const topupPath = "/api/wallet/topup"

// testServerKey: server key palsu untuk menandatangani notifikasi di test.
const testServerKey = "SB-Mid-server-handler-test"

// stubGateway menggantikan panggilan HTTP ke Midtrans; err != nil → CreatePayment gagal.
// ParseNotification memakai parser Midtrans ASLI (signature SHA512 sungguhan) dengan
// testServerKey, sehingga test webhook menguji verifikasi yang sama dengan production.
type stubGateway struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (g *stubGateway) ParseNotification(body []byte) (domain.TopupNotification, error) {
	return midtrans.New(midtrans.Config{ServerKey: testServerKey}).ParseNotification(body)
}

func (g *stubGateway) CreatePayment(_ context.Context, req domain.GatewayPaymentRequest) (domain.GatewayPayment, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if g.err != nil {
		return domain.GatewayPayment{}, g.err
	}
	return domain.GatewayPayment{Token: "snap-" + req.OrderID, RedirectURL: "https://app.sandbox.midtrans.com/snap/v4/redirection/" + req.OrderID}, nil
}

func postTopup(t *testing.T, h http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, topupPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestTopupHandler_Success(t *testing.T) {
	app := newTestApp(t)
	_, wallet, tok := app.seedFunded(t, "budi@mail.com", 0)

	before := time.Now().UTC()
	w := postTopup(t, app.router, tok, `{"amount":"50000"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	d := decodeData(t, w)
	id, err := uuid.Parse(fmt.Sprint(d["topup_id"]))
	if err != nil {
		t.Fatalf("topup_id = %v", d["topup_id"])
	}
	want := map[string]any{
		"order_id": id.String(), "amount": "50000.00", "status": "pending", "currency": "IDR",
		"snap_token":   "snap-" + id.String(),
		"redirect_url": "https://app.sandbox.midtrans.com/snap/v4/redirection/" + id.String(),
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("data[%s] = %#v; want %#v", k, d[k], v)
		}
	}
	exp, err := time.Parse(time.RFC3339Nano, fmt.Sprint(d["expires_at"]))
	if err != nil || !strings.HasSuffix(fmt.Sprint(d["expires_at"]), "Z") {
		t.Errorf("expires_at = %v; want RFC3339 UTC", d["expires_at"])
	}
	if lo, hi := before.Add(59*time.Minute), time.Now().Add(61*time.Minute); exp.Before(lo) || exp.After(hi) {
		t.Errorf("expires_at = %v; want ±60 menit dari sekarang", exp)
	}
	if len(d) != len(want)+2 { // + topup_id, expires_at
		t.Errorf("field response = %v", d)
	}

	// Saldo belum bertambah: credit hanya lewat webhook terverifikasi (T1.15).
	if got := app.balanceOf(t, wallet); got != 0 {
		t.Errorf("saldo = %s; want 0", got)
	}
	if stored, ok := app.ledger.Topups().Get(id); !ok || stored.WalletID != wallet.ID {
		t.Errorf("top-up tersimpan = %+v ok=%v", stored, ok)
	}
}

// Wallet selalu milik pemilik token: field wallet_id/user_id asing di body diabaikan.
func TestTopupHandler_IgnoresForeignWalletInBody(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 0)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)

	w := postTopup(t, app.router, tok, `{"amount":"50000","wallet_id":"`+ani.ID.String()+`","user_id":"`+ani.UserID.String()+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	all := app.ledger.Topups().All()
	if len(all) != 1 || all[0].WalletID != budi.ID {
		t.Errorf("topups = %+v; want milik budi", all)
	}
}

func TestTopupHandler_InvalidInput(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 0)

	for _, tc := range []struct{ name, body, code string }{
		{"number JSON", `{"amount":50000}`, response.CodeValidation},
		{"tanpa amount", `{}`, response.CodeValidation},
		{"ada sen", `{"amount":"50000.50"}`, response.CodeValidation},
		{"di bawah minimum", `{"amount":"9999"}`, response.CodeValidation},
		{"di atas maksimum", `{"amount":"10000001"}`, response.CodeValidation},
		{"negatif", `{"amount":"-50000"}`, response.CodeValidation},
		{"bukan JSON", `amount=50000`, response.CodeBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postTopup(t, app.router, tok, tc.body)
			if w.Code != http.StatusBadRequest || errorCode(t, w) != tc.code {
				t.Errorf("status=%d code=%s; want 400 %s (body=%s)", w.Code, errorCode(t, w), tc.code, w.Body)
			}
		})
	}
	if app.gateway.calls != 0 || len(app.ledger.Topups().All()) != 0 {
		t.Error("input tidak valid tetap memanggil gateway / menyimpan top-up")
	}
}

func TestTopupHandler_GatewayFailure(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 0)
	app.gateway.err = fmt.Errorf("midtrans: %w: HTTP 401: Access denied SB-Mid-server-rahasia", domain.ErrGatewayUnavailable)

	w := postTopup(t, app.router, tok, `{"amount":"50000"}`)
	if w.Code != http.StatusBadGateway || errorCode(t, w) != response.CodePaymentGatewayError {
		t.Fatalf("status=%d code=%s; want 502 PAYMENT_GATEWAY_ERROR", w.Code, errorCode(t, w))
	}
	if strings.Contains(w.Body.String(), "Access denied") || strings.Contains(w.Body.String(), "SB-Mid") {
		t.Errorf("detail gateway bocor ke client: %s", w.Body)
	}
	if all := app.ledger.Topups().All(); len(all) != 1 || all[0].Status != domain.TopupFailed {
		t.Errorf("topups = %+v; want satu baris failed", all)
	}
}

func TestTopupHandler_InactiveAccount(t *testing.T) {
	app := newTestApp(t)
	u, _, tok := app.seedFunded(t, "budi@mail.com", 0)
	app.ledger.SetOwnerActive(u.ID, false)

	w := postTopup(t, app.router, tok, `{"amount":"50000"}`)
	if w.Code != http.StatusForbidden || errorCode(t, w) != response.CodeAccountInactive {
		t.Fatalf("status=%d code=%s; want 403 ACCOUNT_INACTIVE", w.Code, errorCode(t, w))
	}
	if app.gateway.calls != 0 {
		t.Error("gateway dipanggil untuk akun nonaktif")
	}
}
