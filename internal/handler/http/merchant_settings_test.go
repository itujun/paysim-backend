package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func merchantRequest(t *testing.T, h http.Handler, method, path, bearer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRotateAPIKey_OldKeyRejectedNewKeyWorks(t *testing.T) {
	app := newTestApp(t)
	_, oldKey, tok := app.seedMerchant(t)

	w := merchantRequest(t, app.router, http.MethodPost, "/api/merchant/api-key/rotate", tok, "")
	var b struct {
		Data struct {
			APIKey string `json:"api_key"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &b) != nil || !strings.HasPrefix(b.Data.APIKey, "psk_sb_") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := `{"amount":"1000.00"}`
	if r := postPayment(t, app.router, paymentsAPIPath, oldKey, uuid.NewString(), body); r.Code != http.StatusUnauthorized {
		t.Errorf("key lama: %d; want 401", r.Code)
	}
	if r := postPayment(t, app.router, paymentsAPIPath, b.Data.APIKey, uuid.NewString(), body); r.Code != http.StatusCreated {
		t.Errorf("key baru: %d %s", r.Code, r.Body)
	}
	// API key tidak bisa merotasi dirinya sendiri (hanya JWT dashboard).
	if r := merchantRequest(t, app.router, http.MethodPost, "/api/merchant/api-key/rotate", b.Data.APIKey, ""); r.Code != http.StatusUnauthorized {
		t.Errorf("rotasi pakai API key: %d; want 401", r.Code)
	}
}

func TestUpdateCallbackURL_AppliesToNewInvoicesOnly(t *testing.T) {
	app := newTestApp(t)
	m, key, tok := app.seedMerchant(t)
	before := decodePayment(t, postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(), `{"amount":"1000.00"}`))

	w := merchantRequest(t, app.router, http.MethodPatch, "/api/merchant/callback-url", tok, `{"callback_url":" https://baru.test/hook "}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"callback_url":"https://baru.test/hook"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	after := decodePayment(t, postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(), `{"amount":"1000.00"}`))
	if after.Data.CallbackURL != "https://baru.test/hook" {
		t.Errorf("invoice baru callback = %q", after.Data.CallbackURL)
	}
	old, _ := app.ledger.PaymentRequests().Get(before.Data.PaymentID)
	if old.CallbackURL != defaultMerchantHookTo {
		t.Errorf("invoice lama ikut berubah: %q", old.CallbackURL)
	}
	if p := getAuthed(t, app.router, "/api/merchant/profile", tok); !strings.Contains(p.Body.String(), "https://baru.test/hook") {
		t.Errorf("profil: %s", p.Body)
	}

	for _, body := range []string{`{"callback_url":""}`, `{"callback_url":"http://insecure.test"}`, `{"callback_url":"ftp://x"}`, `{}`} {
		if r := merchantRequest(t, app.router, http.MethodPatch, "/api/merchant/callback-url", tok, body); r.Code != http.StatusBadRequest || errorCode(t, r) != "VALIDATION_ERROR" {
			t.Errorf("%s: %d %s", body, r.Code, r.Body)
		}
	}
	app.ledger.SetOwnerActive(m.UserID, false)
	for _, r := range []*httptest.ResponseRecorder{
		merchantRequest(t, app.router, http.MethodPatch, "/api/merchant/callback-url", tok, `{"callback_url":"https://lain.test"}`),
		merchantRequest(t, app.router, http.MethodPost, "/api/merchant/api-key/rotate", tok, ""),
	} {
		if r.Code != http.StatusForbidden || errorCode(t, r) != "ACCOUNT_INACTIVE" {
			t.Errorf("nonaktif: %d %s", r.Code, r.Body)
		}
	}
}

func TestRefundHistory_MerchantAndAdmin(t *testing.T) {
	app := newTestApp(t)
	m, key, tok := app.seedMerchant(t)
	other, otherKey, otherTok := app.seedMerchant(t)
	_, _, userTok := app.seedFunded(t, "payer@mail.com", 100_000_00)
	a := paidViaHTTP(t, app, key, userTok, "1000.00")
	b := paidViaHTTP(t, app, key, userTok, "2000.00")
	c := paidViaHTTP(t, app, otherKey, userTok, "3000.00")
	// a: gagal dulu (saldo merchant 0) lalu berhasil; c: milik merchant lain.
	saved, _ := app.ledger.Merchants().GetByID(context.Background(), m.ID)
	app.ledger.SetMerchantBalance(m.ID, 0)
	if r := postRefund(t, app.router, apiRefundPath(a), key, uuid.NewString(), `{"reason":"rusak"}`); !strings.Contains(r.Body.String(), `"status":"failed"`) {
		t.Fatalf("refund gagal: %s", r.Body)
	}
	app.ledger.SetMerchantBalance(m.ID, saved.Balance)
	for _, id := range []string{a, b} {
		if r := postRefund(t, app.router, apiRefundPath(id), key, uuid.NewString(), ""); r.Code != http.StatusCreated {
			t.Fatalf("refund %s: %d %s", id, r.Code, r.Body)
		}
	}
	if r := postRefund(t, app.router, apiRefundPath(c), otherKey, uuid.NewString(), ""); r.Code != http.StatusCreated {
		t.Fatal(r.Code)
	}

	type item struct {
		PaymentID   string  `json:"payment_id"`
		Status      string  `json:"status"`
		FailureCode *string `json:"failure_code"`
		Amount      string  `json:"amount"`
		MerchantID  string  `json:"merchant_id"`
	}
	list := func(path, bearer string) []item {
		t.Helper()
		w := getAuthed(t, app.router, path, bearer)
		var body struct{ Data []item }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return body.Data
	}
	mine := list("/api/merchant/refunds", tok)
	if len(mine) != 3 || mine[0].PaymentID != b || mine[2].Status != "failed" || mine[2].FailureCode == nil || *mine[2].FailureCode != "insufficient_merchant_balance" {
		t.Fatalf("riwayat merchant: %+v", mine)
	}
	if failed := list("/api/merchant/refunds?status=failed", tok); len(failed) != 1 || failed[0].PaymentID != a {
		t.Errorf("filter failed: %+v", failed)
	}
	if theirs := list("/api/merchant/refunds", otherTok); len(theirs) != 1 || theirs[0].PaymentID != c {
		t.Errorf("merchant lain melihat: %+v", theirs)
	}
	adminTok := app.seedAdmin(t)
	if all := list("/api/admin/refunds", adminTok); len(all) != 4 {
		t.Errorf("admin semua = %d", len(all))
	}
	if only := list("/api/admin/refunds?merchant_id="+other.ID.String(), adminTok); len(only) != 1 || only[0].MerchantID != other.ID.String() {
		t.Errorf("admin per merchant: %+v", only)
	}
	for _, q := range []string{"/api/merchant/refunds?status=pending", "/api/merchant/refunds?limit=0", "/api/admin/refunds?merchant_id=x"} {
		bearer := tok
		if strings.HasPrefix(q, "/api/admin") {
			bearer = adminTok
		}
		if w := getAuthed(t, app.router, q, bearer); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}
