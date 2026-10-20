package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap/zapcore"

	"github.com/itujun/paysim-backend/internal/domain"
)

func (a *testApp) seedAdmin(t *testing.T) string {
	t.Helper()
	u := domain.User{Email: "ops-" + uuid.NewString()[:8] + "@mail.com", PasswordHash: "x"}
	if err := a.users.CreateAdmin(context.Background(), &u); err != nil {
		t.Fatal(err)
	}
	tok, _, _ := a.tokens.Issue(u.ID, string(domain.RoleAdmin))
	return tok
}

func patchStatus(t *testing.T, h http.Handler, tok, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/admin/users/"+id+"/status", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAdminListAccounts(t *testing.T) {
	app := newTestApp(t)
	adminTok := app.seedAdmin(t)
	app.seedFunded(t, "budi@mail.com", 12_345_67)
	app.seedMerchant(t)

	w := getAuthed(t, app.router, "/api/admin/users?q=budi", adminTok)
	var b struct {
		Data []struct {
			Email    string `json:"email"`
			Role     string `json:"role"`
			IsActive bool   `json:"is_active"`
			Wallet   *struct {
				Balance string `json:"balance"`
			} `json:"wallet"`
			Merchant *struct{} `json:"merchant"`
		} `json:"data"`
		Meta struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"meta"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Data) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d := b.Data[0]; d.Email != "budi@mail.com" || d.Role != "user" || !d.IsActive || d.Wallet == nil || d.Wallet.Balance != "12345.67" || d.Merchant != nil {
		t.Errorf("akun = %+v", d)
	}
	if !strings.Contains(getAuthed(t, app.router, "/api/admin/users?role=merchant", adminTok).Body.String(), `"business_name":"Toko"`) {
		t.Error("filter role merchant tanpa ringkasan merchant")
	}
	for _, q := range []string{"role=root", "limit=0", "limit=x", "cursor=rusak"} {
		if w := getAuthed(t, app.router, "/api/admin/users?"+q, adminTok); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}

func TestAdminSetUserStatus(t *testing.T) {
	app := newTestApp(t)
	adminTok := app.seedAdmin(t)
	c := app.newClient(t)
	// User sungguhan login (punya refresh cookie) lalu dinonaktifkan admin.
	if r := c.do(http.MethodPost, "/api/auth/register", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusCreated {
		t.Fatal(r.status)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusOK {
		t.Fatal(r.status)
	}
	u, _ := app.users.GetByEmail(context.Background(), "budi@mail.com")

	w := patchStatus(t, app.router, adminTok, u.ID.String(), `{"is_active":false}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"is_active":false`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if r := c.do(http.MethodPost, "/api/auth/refresh", nil, false); r.status != http.StatusUnauthorized {
		t.Errorf("refresh setelah dinonaktifkan: %d; want 401 (sesi dicabut)", r.status)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusForbidden {
		t.Errorf("login akun nonaktif: %d; want 403", r.status)
	}
	if w := patchStatus(t, app.router, adminTok, u.ID.String(), `{"is_active":true}`); w.Code != http.StatusOK {
		t.Fatalf("aktifkan: %d", w.Code)
	}
	if r := c.do(http.MethodPost, "/api/auth/login", map[string]string{"email": "budi@mail.com", "password": "rahasia123"}, false); r.status != http.StatusOK {
		t.Errorf("login setelah diaktifkan: %d", r.status)
	}

	other := domain.User{Email: "ops2@mail.com", PasswordHash: "x"}
	_ = app.users.CreateAdmin(context.Background(), &other)
	cases := []struct {
		name, id, body string
		status         int
		code           string
	}{
		{"admin dilindungi", other.ID.String(), `{"is_active":false}`, http.StatusUnprocessableEntity, "ADMIN_ACCOUNT_PROTECTED"},
		{"tidak ada", uuid.NewString(), `{"is_active":false}`, http.StatusNotFound, "USER_NOT_FOUND"},
		{"tanpa is_active", u.ID.String(), `{}`, http.StatusBadRequest, "VALIDATION_ERROR"},
		{"id bukan UUID", "abc", `{"is_active":false}`, http.StatusBadRequest, "VALIDATION_ERROR"},
	}
	for _, tc := range cases {
		if w := patchStatus(t, app.router, adminTok, tc.id, tc.body); w.Code != tc.status || errorCode(t, w) != tc.code {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// Jejak audit.
	// Level INFO: tetap tercatat di production (LOG_LEVEL=info).
	if n := app.logs.FilterMessage("admin mengubah status akun").FilterLevelExact(zapcore.InfoLevel).Len(); n != 2 {
		t.Errorf("log audit = %d; want 2", n)
	}
}

// paidInvoiceWithFailedWebhook: checkout asli (ledger payment_out + payment_in, outbox
// payment.succeeded) lalu event ditandai failed lewat jalur worker (klaim → SaveResult).
func paidInvoiceWithFailedWebhook(t *testing.T, app *testApp) (domain.Merchant, domain.Wallet, uuid.UUID) {
	t.Helper()
	m, key, _ := app.seedMerchant(t)
	_, w, tok := app.seedFunded(t, "payer-"+uuid.NewString()[:6]+"@mail.com", 100_000_00)
	id := newInvoice(t, app, key, `{"amount":"25000.50"}`)
	if r := payInvoice(t, app.router, tok, id, uuid.NewString()); r.Code != http.StatusCreated {
		t.Fatalf("bayar %d %s", r.Code, r.Body)
	}
	claimed, err := app.ledger.Webhooks().ClaimDue(context.Background(), time.Now().Add(time.Hour), time.Minute, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("klaim %d %v", len(claimed), err)
	}
	ev := claimed[0].Log
	ev.Status, ev.NextRetryAt, ev.ResponseStatusCode, ev.LastError = domain.WebhookFailed, nil, new(500), new("HTTP 500")
	if err := app.ledger.Webhooks().SaveResult(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	return m, w, ev.ID
}

func TestAdminTransactionsAndWebhooks(t *testing.T) {
	app := newTestApp(t)
	tok := app.seedAdmin(t)
	m, w, evID := paidInvoiceWithFailedWebhook(t, app)

	var tx struct {
		Data []struct {
			Type      string  `json:"type"`
			Direction string  `json:"direction"`
			Amount    string  `json:"amount"`
			PaymentID *string `json:"payment_id"`
			Owner     struct {
				Kind  string    `json:"kind"`
				ID    uuid.UUID `json:"id"`
				Email string    `json:"email"`
			} `json:"owner"`
		} `json:"data"`
	}
	r := getAuthed(t, app.router, "/api/admin/transactions?type=payment_in&type=payment_out", tok)
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &tx) != nil || len(tx.Data) != 2 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if in := tx.Data[0]; in.Type != "payment_in" || in.Direction != "credit" || in.Owner.Kind != "merchant" || in.Owner.ID != m.ID || in.PaymentID == nil {
		t.Errorf("payment_in = %+v", in)
	}
	if out := tx.Data[1]; out.Owner.Kind != "wallet" || out.Owner.ID != w.ID || !strings.HasPrefix(out.Owner.Email, "payer-") || out.Amount != "25000.50" {
		t.Errorf("payment_out = %+v", out)
	}
	if r := getAuthed(t, app.router, "/api/admin/transactions?wallet_id="+w.ID.String(), tok); strings.Count(r.Body.String(), `"type"`) != 1 { // seedFunded tanpa entri ledger → hanya payment_out
		t.Errorf("filter wallet: %s", r.Body)
	}
	for _, q := range []string{"type=xxx", "wallet_id=abc", "merchant_id=abc", "from=2026-10-01", "wallet_id=" + w.ID.String() + "&merchant_id=" + m.ID.String(),
		"from=2026-10-02T00:00:00Z&to=2026-10-01T00:00:00Z"} {
		if r := getAuthed(t, app.router, "/api/admin/transactions?"+q, tok); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, r.Code)
		}
	}

	r = getAuthed(t, app.router, "/api/admin/webhooks?status=failed", tok)
	for _, want := range []string{`"id":"` + evID.String(), `"merchant_name":"Toko"`, `"status":"failed"`, `"attempt_count":1`, `"last_error":"HTTP 500"`, `"response_status_code":500`, `"event_type":"payment.succeeded"`} {
		if !strings.Contains(r.Body.String(), want) {
			t.Errorf("webhooks tanpa %s: %s", want, r.Body)
		}
	}
	if strings.Contains(r.Body.String(), "payload") {
		t.Error("payload ikut terkirim")
	}
	if r := getAuthed(t, app.router, "/api/admin/webhooks?status=sent", tok); r.Code != http.StatusBadRequest {
		t.Errorf("status asing: %d", r.Code)
	}

	retry := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/"+id+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.router.ServeHTTP(rec, req)
		return rec
	}
	if r := retry(evID.String()); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"status":"retrying"`) || !strings.Contains(r.Body.String(), `"attempt_count":1`) {
		t.Fatalf("retry %d %s", r.Code, r.Body)
	}
	if again, _ := app.ledger.Webhooks().ClaimDue(context.Background(), time.Now().Add(time.Second), time.Minute, 10); len(again) != 1 || again[0].Log.AttemptCount != 2 {
		t.Errorf("tidak bisa diklaim lagi setelah retry: %+v", again)
	}
	for _, tc := range []struct {
		id     string
		status int
		code   string
	}{{evID.String(), http.StatusConflict, "WEBHOOK_NOT_RETRYABLE"}, {uuid.NewString(), http.StatusNotFound, "WEBHOOK_NOT_FOUND"}, {"abc", http.StatusBadRequest, "VALIDATION_ERROR"}} {
		if r := retry(tc.id); r.Code != tc.status || errorCode(t, r) != tc.code {
			t.Errorf("%s: %d %s", tc.id, r.Code, r.Body)
		}
	}
	if n := app.logs.FilterMessage("admin mengirim ulang webhook").FilterLevelExact(zapcore.InfoLevel).Len(); n != 1 {
		t.Errorf("log audit retry = %d", n)
	}
}
