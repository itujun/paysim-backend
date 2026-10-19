package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegisterMerchant_ReturnsWebhookSecretOnce(t *testing.T) {
	app := newTestApp(t)
	c := app.newClient(t)
	r := c.do(http.MethodPost, "/api/auth/register/merchant", map[string]string{
		"email": "toko@mail.com", "password": "rahasia123", "business_name": "Toko", "callback_url": "https://toko.test/hook",
	}, false)
	if r.status != http.StatusCreated || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d", r.status)
	}
	secret, _ := r.body["webhook_secret"].(string)
	if !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("webhook_secret = %q", secret)
	}
	u, err := app.users.GetByEmail(context.Background(), "toko@mail.com")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := app.users.MerchantOf(u.ID)
	plain, err := app.secrets.Open(m.WebhookSecretEnc)
	if err != nil || string(plain) != secret {
		t.Fatalf("secret tersimpan tidak cocok: %q %v", plain, err)
	}
}

func TestRotateWebhookSecret(t *testing.T) {
	app := newTestApp(t)
	m, _, tok := app.seedMerchant(t)
	rotate := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/merchant/webhook-secret/rotate", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		app.router.ServeHTTP(w, req)
		return w
	}
	secretOf := func(w *httptest.ResponseRecorder) string {
		var b struct {
			Data struct {
				WebhookSecret string `json:"webhook_secret"`
			} `json:"data"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &b) != nil {
			t.Fatalf("rotate %d: %s", w.Code, w.Body)
		}
		return b.Data.WebhookSecret
	}

	w := rotate(tok)
	a := secretOf(w)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(a, "whsec_") {
		t.Errorf("respons rotate: %q %s", w.Header().Get("Cache-Control"), w.Body)
	}
	b := secretOf(rotate(tok))
	stored, _ := app.ledger.Merchants().GetByID(context.Background(), m.ID)
	if plain, err := app.secrets.Open(stored.WebhookSecretEnc); a == b || err != nil || string(plain) != b {
		t.Errorf("secret tersimpan %q; want rotasi terakhir %q", plain, b)
	}

	app.ledger.SetOwnerActive(m.UserID, false)
	if w := rotate(tok); w.Code != http.StatusForbidden || errorCode(t, w) != "ACCOUNT_INACTIVE" {
		t.Errorf("nonaktif: %d %s", w.Code, w.Body)
	}
}
