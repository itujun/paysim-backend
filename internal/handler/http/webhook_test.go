package http

import (
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap/zapcore"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const midtransWebhookPath = "/api/webhooks/midtrans"

// midtransNotification membuat body notifikasi bertanda tangan seperti Midtrans.
func midtransNotification(orderID, transactionStatus, grossAmount, key string) string {
	statusCode := map[string]string{"settlement": "200", "capture": "200", "pending": "201", "expire": "407"}[transactionStatus]
	if statusCode == "" {
		statusCode = "202"
	}
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + key))
	b, _ := json.Marshal(map[string]string{
		"order_id": orderID, "status_code": statusCode, "gross_amount": grossAmount,
		"transaction_status": transactionStatus, "fraud_status": "accept", "payment_type": "bank_transfer",
		"signature_key": hex.EncodeToString(sum[:]),
	})
	return string(b)
}

// postWebhook tanpa header Authorization: route ini publik.
func postWebhook(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, midtransWebhookPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// seedTopup membuat top-up pending lewat endpoint asli.
func (a *testApp) seedTopup(t *testing.T, email, amount string) domain.Topup {
	t.Helper()
	_, _, tok := a.seedFunded(t, email, 0)
	w := postTopup(t, a.router, tok, `{"amount":"`+amount+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("seed topup: %d %s", w.Code, w.Body)
	}
	tp, _ := a.ledger.Topups().Get(uuid.MustParse(decodeData(t, w)["topup_id"].(string)))
	return tp
}

func (a *testApp) topupStatus(t *testing.T, tp domain.Topup) domain.TopupStatus {
	t.Helper()
	got, _ := a.ledger.Topups().Get(tp.ID)
	return got.Status
}

func TestMidtransWebhook_Expire(t *testing.T) {
	app := newTestApp(t)
	tp := app.seedTopup(t, "budi@mail.com", "50000")

	w := postWebhook(t, app.router, midtransNotification(tp.OrderID, "expire", "50000.00", testServerKey))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("status=%d body=%s; want 200", w.Code, w.Body)
	}
	if got := app.topupStatus(t, tp); got != domain.TopupExpired {
		t.Errorf("status = %s; want expired", got)
	}
	// Duplikat → tetap 200 (Midtrans berhenti mengulang).
	if w := postWebhook(t, app.router, midtransNotification(tp.OrderID, "expire", "50000.00", testServerKey)); w.Code != http.StatusOK {
		t.Errorf("duplikat: status = %d; want 200", w.Code)
	}
}

func TestMidtransWebhook_InvalidSignature(t *testing.T) {
	app := newTestApp(t)
	tp := app.seedTopup(t, "budi@mail.com", "50000")

	w := postWebhook(t, app.router, midtransNotification(tp.OrderID, "expire", "50000.00", "SB-Mid-server-penyerang"))
	if w.Code != http.StatusUnauthorized || errorCode(t, w) != response.CodeInvalidSignature {
		t.Fatalf("status=%d code=%s; want 401 INVALID_SIGNATURE", w.Code, errorCode(t, w))
	}
	if got := app.topupStatus(t, tp); got != domain.TopupPending {
		t.Errorf("status = %s; payload palsu tidak boleh mengubah apa pun", got)
	}
}

func TestMidtransWebhook_Responses(t *testing.T) {
	app := newTestApp(t)
	tp := app.seedTopup(t, "budi@mail.com", "50000")
	failed := app.seedTopup(t, "ani@mail.com", "20000")
	if w := postWebhook(t, app.router, midtransNotification(failed.OrderID, "deny", "20000.00", testServerKey)); w.Code != http.StatusOK {
		t.Fatalf("seed failed: %d %s", w.Code, w.Body)
	}

	for _, tc := range []struct {
		name, body string
		status     int
		code       string
		level      zapcore.Level // level log request (middleware.Logger)
	}{
		{"bukan JSON", `order_id=1`, http.StatusBadRequest, response.CodeBadRequest, zapcore.WarnLevel},
		{"field kosong", `{"order_id":"x"}`, http.StatusBadRequest, response.CodeBadRequest, zapcore.WarnLevel},
		{"order tidak dikenal", midtransNotification("smoke-1792097608", "expire", "10000.00", testServerKey), http.StatusNotFound, response.CodeTopupNotFound, zapcore.WarnLevel},
		// Anomali: dibalas 200 (mengulang tidak membantu), dicatat ERROR oleh middleware.Logger.
		{"nominal beda", midtransNotification(tp.OrderID, "expire", "5000000.00", testServerKey), http.StatusOK, "", zapcore.ErrorLevel},
		{"settlement setelah failed", midtransNotification(failed.OrderID, "settlement", "20000.00", testServerKey), http.StatusOK, "", zapcore.ErrorLevel},
		{"status diabaikan", midtransNotification(tp.OrderID, "chargeback", "50000.00", testServerKey), http.StatusOK, "", zapcore.ErrorLevel},
		{"pending", midtransNotification(tp.OrderID, "pending", "50000.00", testServerKey), http.StatusOK, "", zapcore.InfoLevel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postWebhook(t, app.router, tc.body)
			if w.Code != tc.status {
				t.Fatalf("status = %d; want %d (body=%s)", w.Code, tc.status, w.Body)
			}
			if tc.code != "" && errorCode(t, w) != tc.code {
				t.Errorf("code = %s; want %s", errorCode(t, w), tc.code)
			}
			// Anomali dibalas 200 — tanpa log ERROR, tidak ada yang tahu uang & saldo tidak sinkron.
			entries := app.logs.TakeAll()
			if last := entries[len(entries)-1]; last.Level != tc.level {
				t.Errorf("level log = %s; want %s", last.Level, tc.level)
			}
		})
	}
	if got := app.topupStatus(t, tp); got != domain.TopupPending {
		t.Errorf("status = %s; tidak satu pun kasus di atas boleh mengubah top-up", got)
	}
	if got := app.topupStatus(t, failed); got != domain.TopupFailed {
		t.Errorf("status = %s; settlement setelah failed tidak boleh diterapkan", got)
	}
}

func TestMidtransWebhook_SettlementCredits(t *testing.T) {
	app := newTestApp(t)
	_, w, tok := app.seedFunded(t, "budi@mail.com", 0)
	res := postTopup(t, app.router, tok, `{"amount":"50000"}`)
	tp, _ := app.ledger.Topups().Get(uuid.MustParse(decodeData(t, res)["topup_id"].(string)))

	for range 2 { // kedua = duplikat → tetap 200, tanpa credit kedua
		if r := postWebhook(t, app.router, midtransNotification(tp.OrderID, "settlement", "50000.00", testServerKey)); r.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s; want 200", r.Code, r.Body)
		}
	}
	if got := app.balanceOf(t, w); got != 50_000_00 {
		t.Errorf("saldo = %s; want 50000.00", got)
	}
	if got := app.topupStatus(t, tp); got != domain.TopupSuccess {
		t.Errorf("status = %s; want success", got)
	}
	// Saldo terlihat lewat endpoint saldo yang sama dengan yang dipakai frontend.
	if d := decodeData(t, getBalance(t, app.router, tok)); d["balance"] != "50000.00" {
		t.Errorf("GET balance = %v; want 50000.00", d["balance"])
	}
}

// Overflow saat credit: mengulang tidak membantu → 200 + log ERROR, top-up tetap pending.
func TestMidtransWebhook_OverflowIs200WithError(t *testing.T) {
	app := newTestApp(t)
	_, w, tok := app.seedFunded(t, "budi@mail.com", domain.MaxMoney-10_000_00)
	res := postTopup(t, app.router, tok, `{"amount":"50000"}`)
	tp, _ := app.ledger.Topups().Get(uuid.MustParse(decodeData(t, res)["topup_id"].(string)))
	app.logs.TakeAll()

	r := postWebhook(t, app.router, midtransNotification(tp.OrderID, "settlement", "50000.00", testServerKey))
	if r.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s; want 200", r.Code, r.Body)
	}
	if entries := app.logs.TakeAll(); len(entries) == 0 || entries[len(entries)-1].Level != zapcore.ErrorLevel {
		t.Errorf("log = %+v; want level ERROR", entries)
	}
	if got := app.balanceOf(t, w); got != domain.MaxMoney-10_000_00 {
		t.Errorf("saldo = %s; want tidak berubah", got)
	}
	if got := app.topupStatus(t, tp); got != domain.TopupPending {
		t.Errorf("status = %s; want tetap pending (rollback)", got)
	}
}
