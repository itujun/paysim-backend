package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/middleware"
)

func checkoutPath(id string) string { return "/api/payments/" + id + "/pay" }

func payInvoice(t *testing.T, h http.Handler, token, id, idemKey string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, checkoutPath(id), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if idemKey != "" {
		req.Header.Set(middleware.HeaderIdempotencyKey, idemKey)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func getCheckout(t *testing.T, h http.Handler, token, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/payments/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// newInvoice: merchant membuat invoice lewat Payment API (jalur asli), mengembalikan payment_id.
func newInvoice(t *testing.T, app *testApp, apiKey, body string) string {
	t.Helper()
	return decodePayment(t, postPayment(t, app.router, paymentsAPIPath, apiKey, uuid.NewString(), body)).Data.PaymentID.String()
}

func TestCheckout_FullFlow(t *testing.T) {
	app := newTestApp(t)
	m, key, _ := app.seedMerchant(t)
	_, w, tok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	id := newInvoice(t, app, key, `{"amount":"25000.50","description":"Kopi"}`)

	// Halaman checkout: data untuk pembayar, tanpa detail integrasi merchant.
	view := getCheckout(t, app.router, tok, id)
	if view.Code != http.StatusOK {
		t.Fatalf("GET checkout %d: %s", view.Code, view.Body)
	}
	for _, want := range []string{`"merchant_name":"Toko"`, `"amount":"25000.50"`, `"status":"pending"`, `"paid_by_me":false`, `"paid_at":null`} {
		if !strings.Contains(view.Body.String(), want) {
			t.Errorf("view tanpa %s: %s", want, view.Body)
		}
	}
	for _, leak := range []string{"callback_url", "merchant_id", "toko.test"} {
		if strings.Contains(view.Body.String(), leak) {
			t.Errorf("view membocorkan %s: %s", leak, view.Body)
		}
	}

	idem := uuid.NewString()
	first := payInvoice(t, app.router, tok, id, idem)
	if first.Code != http.StatusCreated || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("checkout %d: %s", first.Code, first.Body)
	}
	var body struct {
		Data struct {
			PaymentID    string    `json:"payment_id"`
			Status       string    `json:"status"`
			Amount       string    `json:"amount"`
			PaidAt       time.Time `json:"paid_at"`
			ReferenceID  uuid.UUID `json:"reference_id"`
			WalletID     uuid.UUID `json:"wallet_id"`
			BalanceAfter string    `json:"balance_after"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	d := body.Data
	if d.PaymentID != id || d.Status != "paid" || d.Amount != "25000.50" || d.BalanceAfter != "74999.50" ||
		d.WalletID != w.ID || d.ReferenceID == uuid.Nil || d.PaidAt.Location() != time.UTC {
		t.Errorf("body checkout salah: %+v", d)
	}
	if got := app.ledger.MerchantBalance(m.ID); got != 25_000_50 {
		t.Errorf("saldo merchant %s", got)
	}
	if got := app.balanceOf(t, w); got != 74_999_50 {
		t.Errorf("saldo wallet %s", got)
	}

	// Key sama → replay byte-identik dari store Idempotency.
	replay := payInvoice(t, app.router, tok, id, idem)
	if replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Errorf("replay: header=%q body=%s", replay.Header().Get("Idempotent-Replayed"), replay.Body)
	}
	// Key baru (tab lain) DAN key lama setelah state Redis hilang → rekonstruksi dari DB, body identik.
	for name, k := range map[string]string{"key baru": uuid.NewString(), "store hilang": idem} {
		app.idem.Flush()
		again := payInvoice(t, app.router, tok, id, k)
		if again.Code != http.StatusCreated || again.Body.String() != first.Body.String() || again.Header().Get("Idempotent-Replayed") != "" {
			t.Errorf("%s: status %d body %s; want 201 identik tanpa header replay", name, again.Code, again.Body)
		}
	}
	if got := app.balanceOf(t, w); got != 74_999_50 {
		t.Errorf("saldo setelah retry %s; want didebit sekali", got)
	}

	after := getCheckout(t, app.router, tok, id)
	if !strings.Contains(after.Body.String(), `"status":"paid"`) || !strings.Contains(after.Body.String(), `"paid_by_me":true`) {
		t.Errorf("view setelah bayar: %s", after.Body)
	}
}

// Regresi fingerprint T2.4: key yang sama dipakai untuk invoice lain (body checkout kosong, id di
// path) dulu akan memutar ulang respons invoice pertama — invoice kedua tidak terbayar.
func TestCheckout_SameKeyDifferentInvoiceRejected(t *testing.T) {
	app := newTestApp(t)
	_, key, _ := app.seedMerchant(t)
	_, w, tok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	a := newInvoice(t, app, key, `{"amount":"1000"}`)
	b := newInvoice(t, app, key, `{"amount":"2000"}`)
	idem := uuid.NewString()
	if r := payInvoice(t, app.router, tok, a, idem); r.Code != http.StatusCreated {
		t.Fatalf("invoice A: %d %s", r.Code, r.Body)
	}
	r := payInvoice(t, app.router, tok, b, idem)
	if r.Code != http.StatusUnprocessableEntity || errorCode(t, r) != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("invoice B dengan key A: %d %s; want 422 IDEMPOTENCY_KEY_REUSED", r.Code, r.Body)
	}
	if got := app.balanceOf(t, w); got != 99_000_00 {
		t.Errorf("saldo %s", got)
	}
}

func TestCheckout_Errors(t *testing.T) {
	app := newTestApp(t)
	m, key, _ := app.seedMerchant(t)
	_, _, rich := app.seedFunded(t, "rich@mail.com", 1_000_000_00)
	_, _, poor := app.seedFunded(t, "poor@mail.com", 1_00)
	_, _, merchantTok := app.seedMerchant(t)

	paidByOther := newInvoice(t, app, key, `{"amount":"10"}`)
	if r := payInvoice(t, app.router, rich, paidByOther, uuid.NewString()); r.Code != http.StatusCreated {
		t.Fatal(r.Body)
	}
	expired := newInvoice(t, app, key, `{"amount":"10","expires_in":300}`)
	stored, _ := app.ledger.PaymentRequests().Get(uuid.MustParse(expired))
	stored.CreatedAt, stored.ExpiresAt = stored.CreatedAt.Add(-time.Hour), stored.ExpiresAt.Add(-time.Hour)
	app.ledger.PaymentRequests().Put(stored)
	pricey := newInvoice(t, app, key, `{"amount":"5"}`)

	cases := []struct {
		name, token, id string
		status          int
		code            string
	}{
		{"dibayar user lain", poor, paidByOther, http.StatusConflict, "PAYMENT_ALREADY_PAID"},
		{"lewat batas", rich, expired, http.StatusUnprocessableEntity, "PAYMENT_EXPIRED"},
		{"saldo kurang", poor, pricey, http.StatusUnprocessableEntity, "INSUFFICIENT_BALANCE"},
		{"tidak ada", rich, uuid.NewString(), http.StatusNotFound, "PAYMENT_NOT_FOUND"},
		{"id bukan UUID", rich, "abc", http.StatusBadRequest, "VALIDATION_ERROR"},
		{"merchant (bukan user)", merchantTok, pricey, http.StatusForbidden, "FORBIDDEN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := payInvoice(t, app.router, tc.token, tc.id, uuid.NewString())
			if r.Code != tc.status || errorCode(t, r) != tc.code {
				t.Fatalf("status %d body %s; want %d %s", r.Code, r.Body, tc.status, tc.code)
			}
		})
	}

	t.Run("tanpa Idempotency-Key", func(t *testing.T) {
		if r := payInvoice(t, app.router, rich, pricey, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("status %d", r.Code)
		}
	})
	t.Run("halaman checkout: lewat batas tampil expired, tidak ada 404", func(t *testing.T) {
		if v := getCheckout(t, app.router, rich, expired); !strings.Contains(v.Body.String(), `"status":"expired"`) {
			t.Errorf("view: %s", v.Body)
		}
		if v := getCheckout(t, app.router, rich, uuid.NewString()); v.Code != http.StatusNotFound || errorCode(t, v) != "PAYMENT_NOT_FOUND" {
			t.Errorf("view tidak ada: %d %s", v.Code, v.Body)
		}
	})
	t.Run("merchant nonaktif", func(t *testing.T) {
		id := newInvoice(t, app, key, `{"amount":"1"}`)
		app.ledger.SetOwnerActive(m.UserID, false)
		defer app.ledger.SetOwnerActive(m.UserID, true)
		r := payInvoice(t, app.router, rich, id, uuid.NewString())
		if r.Code != http.StatusUnprocessableEntity || errorCode(t, r) != "MERCHANT_INACTIVE" {
			t.Fatalf("status %d body %s", r.Code, r.Body)
		}
	})
	if got := app.ledger.MerchantBalance(m.ID); got != 10_00 {
		t.Errorf("saldo merchant %s; want hanya invoice yang sukses (10.00)", got)
	}
}
