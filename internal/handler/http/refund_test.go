package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/middleware"
)

func postRefund(t *testing.T, h http.Handler, path, bearer, idemKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(http.MethodPost, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if idemKey != "" {
		req.Header.Set(middleware.HeaderIdempotencyKey, idemKey)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func apiRefundPath(id string) string      { return "/api/payments/" + id + "/refund" }
func merchantRefundPath(id string) string { return "/api/merchant/payments/" + id + "/refund" }

// paidViaHTTP: invoice dibuat merchant (API key) lalu dibayar user lewat checkout HTTP.
func paidViaHTTP(t *testing.T, app *testApp, apiKey, userTok, amount string) string {
	t.Helper()
	id := newInvoice(t, app, apiKey, `{"amount":"`+amount+`"}`)
	if r := payInvoice(t, app.router, userTok, id, uuid.NewString()); r.Code != http.StatusCreated {
		t.Fatalf("checkout: %d %s", r.Code, r.Body)
	}
	return id
}

func TestRefund_BothEntrancesAndSharedIdempotency(t *testing.T) {
	app := newTestApp(t)
	m, key, mtok := app.seedMerchant(t)
	_, w, utok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	a := paidViaHTTP(t, app, key, utok, "25000.50")
	b := paidViaHTTP(t, app, key, utok, "1000")

	idem := uuid.NewString()
	first := postRefund(t, app.router, apiRefundPath(a), key, idem, `{"reason":" Barang rusak "}`)
	if first.Code != http.StatusCreated || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("refund API key: %d %s", first.Code, first.Body)
	}
	var body struct {
		Data struct {
			RefundID    uuid.UUID `json:"refund_id"`
			PaymentID   string    `json:"payment_id"`
			Amount      string    `json:"amount"`
			Status      string    `json:"status"`
			FailureCode *string   `json:"failure_code"`
			Reason      string    `json:"reason"`
			ReferenceID uuid.UUID `json:"reference_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	d := body.Data
	if d.PaymentID != a || d.Amount != "25000.50" || d.Status != "succeeded" || d.FailureCode != nil ||
		d.Reason != "Barang rusak" || d.RefundID == uuid.Nil || d.ReferenceID == uuid.Nil {
		t.Errorf("body = %+v", d)
	}
	if got := app.balanceOf(t, w); got != 100_000_00-1_000_00 {
		t.Errorf("saldo pembayar %s; want 99000.00 (refund 25000.50 kembali)", got)
	}
	if got := app.ledger.MerchantBalance(m.ID); got != 1_000_00 {
		t.Errorf("saldo merchant %s", got)
	}

	// Key sama lewat dashboard = replay (scope bersama), body identik.
	replay := postRefund(t, app.router, merchantRefundPath(a), mtok, idem, `{"reason":" Barang rusak "}`)
	if replay.Header().Get("Idempotent-Replayed") != "true" || replay.Body.String() != first.Body.String() {
		t.Errorf("replay lintas pintu: %q %s", replay.Header().Get("Idempotent-Replayed"), replay.Body)
	}
	// Store Redis hilang → backstop reference_id di DB → body identik, tanpa refund kedua.
	app.idem.Flush()
	again := postRefund(t, app.router, apiRefundPath(a), key, idem, `{"reason":" Barang rusak "}`)
	if again.Code != http.StatusCreated || again.Body.String() != first.Body.String() {
		t.Errorf("backstop: %d %s", again.Code, again.Body)
	}
	// Key sama untuk invoice lain → 422 (path param ikut fingerprint), invoice b tidak tersentuh.
	if r := postRefund(t, app.router, apiRefundPath(b), key, idem, `{"reason":" Barang rusak "}`); r.Code != http.StatusUnprocessableEntity || errorCode(t, r) != "IDEMPOTENCY_KEY_REUSED" {
		t.Errorf("key sama invoice lain: %d %s", r.Code, r.Body)
	}
	// Tanpa body (alasan opsional) lewat dashboard.
	if r := postRefund(t, app.router, merchantRefundPath(b), mtok, uuid.NewString(), ""); r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"reason":null`) {
		t.Errorf("tanpa body: %d %s", r.Code, r.Body)
	}
	events := 0
	for _, e := range app.ledger.Webhooks().All() {
		if e.EventType == domain.WebhookRefundSucceeded {
			events++
		}
	}
	if events != 2 {
		t.Errorf("%d webhook refund.succeeded; want 2", events)
	}
}

func TestRefund_Errors(t *testing.T) {
	app := newTestApp(t)
	m, key, _ := app.seedMerchant(t)
	_, otherKey, _ := app.seedMerchant(t)
	_, _, utok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	paidID := paidViaHTTP(t, app, key, utok, "10")
	refunded := paidViaHTTP(t, app, key, utok, "10")
	if r := postRefund(t, app.router, apiRefundPath(refunded), key, uuid.NewString(), ""); r.Code != http.StatusCreated {
		t.Fatal(r.Body)
	}
	pending := newInvoice(t, app, key, `{"amount":"10"}`)

	cases := []struct {
		name, key, id, body string
		status              int
		code                string
	}{
		{"invoice merchant lain", otherKey, paidID, "", http.StatusNotFound, "PAYMENT_NOT_FOUND"},
		{"tidak ada", key, uuid.NewString(), "", http.StatusNotFound, "PAYMENT_NOT_FOUND"},
		{"sudah di-refund", key, refunded, "", http.StatusConflict, "PAYMENT_ALREADY_REFUNDED"},
		{"belum dibayar", key, pending, "", http.StatusUnprocessableEntity, "PAYMENT_NOT_REFUNDABLE"},
		{"alasan 256", key, paidID, `{"reason":"` + strings.Repeat("a", 256) + `"}`, http.StatusBadRequest, "VALIDATION_ERROR"},
		{"id bukan UUID", key, "abc", "", http.StatusBadRequest, "VALIDATION_ERROR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := postRefund(t, app.router, apiRefundPath(tc.id), tc.key, uuid.NewString(), tc.body)
			if r.Code != tc.status || errorCode(t, r) != tc.code {
				t.Fatalf("status %d body %s; want %d %s", r.Code, r.Body, tc.status, tc.code)
			}
		})
	}
	t.Run("tanpa Idempotency-Key", func(t *testing.T) {
		if r := postRefund(t, app.router, apiRefundPath(paidID), key, "", ""); r.Code != http.StatusBadRequest {
			t.Fatalf("status %d", r.Code)
		}
	})
	t.Run("eksekusi gagal → 201 status failed + failure_code", func(t *testing.T) {
		app.ledger.SetMerchantBalance(m.ID, 0)
		r := postRefund(t, app.router, apiRefundPath(paidID), key, uuid.NewString(), "")
		if r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"status":"failed"`) ||
			!strings.Contains(r.Body.String(), `"failure_code":"insufficient_merchant_balance"`) {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
	})
	t.Run("merchant nonaktif", func(t *testing.T) {
		app.ledger.SetOwnerActive(m.UserID, false)
		if r := postRefund(t, app.router, apiRefundPath(paidID), key, uuid.NewString(), ""); r.Code != http.StatusForbidden {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
	})
}
