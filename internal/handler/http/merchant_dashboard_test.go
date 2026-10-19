package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func getAuthed(t *testing.T, h http.Handler, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestMerchantProfile(t *testing.T) {
	app := newTestApp(t)
	m, _, tok := app.seedMerchant(t)
	w := getAuthed(t, app.router, "/api/merchant/profile", tok)
	var b struct {
		Data struct {
			MerchantID              uuid.UUID `json:"merchant_id"`
			BusinessName            string    `json:"business_name"`
			CallbackURL             string    `json:"callback_url"`
			Balance                 string    `json:"balance"`
			WebhookSecretConfigured bool      `json:"webhook_secret_configured"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &b) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b.Data.MerchantID != m.ID || b.Data.BusinessName != "Toko" || b.Data.Balance != "0.00" ||
		b.Data.CallbackURL != defaultMerchantHookTo || b.Data.WebhookSecretConfigured {
		t.Errorf("profil = %+v (merchant seed tanpa secret)", b.Data)
	}
	// Setelah rotate → secret terkonfigurasi.
	req := httptest.NewRequest(http.MethodPost, "/api/merchant/webhook-secret/rotate", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	app.router.ServeHTTP(httptest.NewRecorder(), req)
	_ = json.Unmarshal(getAuthed(t, app.router, "/api/merchant/profile", tok).Body.Bytes(), &b)
	if !b.Data.WebhookSecretConfigured {
		t.Error("webhook_secret_configured tetap false setelah rotate")
	}
}

func TestListMerchantPayments(t *testing.T) {
	app := newTestAppWith(t, appOptions{publicURL: "https://paysim.test"})
	_, key, tok := app.seedMerchant(t)
	_, otherKey, _ := app.seedMerchant(t)
	_, _, utok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	paid := paidViaHTTP(t, app, key, utok, "10")
	pending := newInvoice(t, app, key, `{"amount":"20","description":"Kopi"}`)
	newInvoice(t, app, otherKey, `{"amount":"30"}`)

	type item struct {
		PaymentID   string  `json:"payment_id"`
		Amount      string  `json:"amount"`
		Status      string  `json:"status"`
		Description *string `json:"description"`
		CheckoutURL *string `json:"checkout_url"`
		PaidAt      *string `json:"paid_at"`
		Webhook     *struct {
			EventType    string `json:"event_type"`
			Status       string `json:"status"`
			AttemptCount int    `json:"attempt_count"`
		} `json:"webhook"`
	}
	var b struct {
		Data []item `json:"data"`
		Meta struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"meta"`
	}
	w := getAuthed(t, app.router, "/api/merchant/payments?limit=1", tok)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Data) != 1 || b.Meta.NextCursor == nil {
		t.Fatalf("halaman 1: %d %s", w.Code, w.Body)
	}
	if b.Data[0].PaymentID != pending || b.Data[0].Status != "pending" || b.Data[0].Webhook != nil ||
		*b.Data[0].Description != "Kopi" || *b.Data[0].CheckoutURL != "https://paysim.test/pay/"+pending {
		t.Errorf("invoice terbaru = %+v", b.Data[0])
	}
	w = getAuthed(t, app.router, "/api/merchant/payments?limit=1&cursor="+*b.Meta.NextCursor, tok)
	b.Meta.NextCursor = nil
	if json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Data) != 1 || b.Meta.NextCursor != nil {
		t.Fatalf("halaman 2: %s", w.Body)
	}
	if d := b.Data[0]; d.PaymentID != paid || d.Status != "paid" || d.PaidAt == nil || d.Webhook == nil ||
		d.Webhook.EventType != "payment.succeeded" || d.Webhook.Status != "pending" || d.Webhook.AttemptCount != 0 {
		t.Errorf("invoice dibayar = %+v (webhook %+v)", d, d.Webhook)
	}
	for _, q := range []string{"limit=0", "limit=x", "cursor=rusak"} {
		if w := getAuthed(t, app.router, "/api/merchant/payments?"+q, tok); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}
