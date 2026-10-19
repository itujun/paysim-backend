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

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/middleware"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

const (
	paymentsAPIPath       = "/api/payments"
	merchantPaymentsPath  = "/api/merchant/payments"
	defaultMerchantHookTo = "https://toko.test/default-hook"
)

// seedMerchant: merchant lewat register atomik (users + merchants) + API key mentah + access token.
func (a *testApp) seedMerchant(t *testing.T) (domain.Merchant, string, string) {
	t.Helper()
	key := randtoken.New("psk_sb_")
	u := domain.User{Email: "m-" + uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	m := domain.Merchant{BusinessName: "Toko", APIKeyHash: randtoken.Hash(key), CallbackURL: defaultMerchantHookTo}
	if err := a.users.CreateWithMerchant(context.Background(), &u, &m); err != nil {
		t.Fatal(err)
	}
	tok, _, err := a.tokens.Issue(u.ID, string(domain.RoleMerchant))
	if err != nil {
		t.Fatal(err)
	}
	return m, key, tok
}

// merchantAPIKey: API key merchant baru yang sah (matriks RBAC & test rate limit).
func (a *testApp) merchantAPIKey(t *testing.T) string {
	t.Helper()
	_, key, _ := a.seedMerchant(t)
	return key
}

func postPayment(t *testing.T, h http.Handler, path, bearer, idemKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	if idemKey != "" {
		req.Header.Set(middleware.HeaderIdempotencyKey, idemKey)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type paymentBody struct {
	Data struct {
		PaymentID   uuid.UUID `json:"payment_id"`
		MerchantID  uuid.UUID `json:"merchant_id"`
		Amount      string    `json:"amount"`
		Currency    string    `json:"currency"`
		Description *string   `json:"description"`
		CallbackURL string    `json:"callback_url"`
		Status      string    `json:"status"`
		ExpiresAt   time.Time `json:"expires_at"`
		CreatedAt   time.Time `json:"created_at"`
		CheckoutURL *string   `json:"checkout_url"`
	} `json:"data"`
}

func decodePayment(t *testing.T, w *httptest.ResponseRecorder) paymentBody {
	t.Helper()
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var b paymentBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCreatePayment_BothEntrances(t *testing.T) {
	app := newTestAppWith(t, appOptions{publicURL: "https://paysim.test"})
	m, key, tok := app.seedMerchant(t)

	for name, call := range map[string]func() *httptest.ResponseRecorder{
		"API key": func() *httptest.ResponseRecorder {
			return postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(), `{"amount":"150000.50","description":" Order #42 "}`)
		},
		"dashboard JWT": func() *httptest.ResponseRecorder {
			return postPayment(t, app.router, merchantPaymentsPath, tok, uuid.NewString(), `{"amount":"150000.50","description":" Order #42 "}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := call()
			b := decodePayment(t, w).Data
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q", w.Header().Get("Cache-Control"))
			}
			if b.MerchantID != m.ID || b.Amount != "150000.50" || b.Currency != "IDR" || b.Status != "pending" ||
				b.Description == nil || *b.Description != "Order #42" || b.CallbackURL != defaultMerchantHookTo {
				t.Errorf("body salah: %+v", b)
			}
			if got := b.ExpiresAt.Sub(b.CreatedAt); got != 24*time.Hour || b.CreatedAt.Location() != time.UTC {
				t.Errorf("TTL = %v, zona %v; want 24 jam UTC", got, b.CreatedAt.Location())
			}
			if b.CheckoutURL == nil || *b.CheckoutURL != "https://paysim.test/pay/"+b.PaymentID.String() {
				t.Errorf("checkout_url = %v", b.CheckoutURL)
			}
			stored, ok := app.ledger.PaymentRequests().Get(b.PaymentID)
			if !ok || stored.MerchantID != m.ID || !stored.CreatedAt.Equal(b.CreatedAt) {
				t.Errorf("invoice tersimpan = %+v (ada=%v)", stored, ok)
			}
		})
	}
}

func TestCreatePayment_OverridesAndNoPublicURL(t *testing.T) {
	app := newTestApp(t) // PUBLIC_APP_URL kosong
	_, key, _ := app.seedMerchant(t)
	w := postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(),
		`{"amount":"1.00","callback_url":"https://override.test/hook","expires_in":300}`)
	b := decodePayment(t, w).Data
	if b.CallbackURL != "https://override.test/hook" || b.Description != nil || b.CheckoutURL != nil {
		t.Errorf("body salah: %+v", b)
	}
	if got := b.ExpiresAt.Sub(b.CreatedAt); got != 5*time.Minute {
		t.Errorf("TTL = %v; want 5m", got)
	}
	// null eksplisit di JSON (kontrak stabil untuk klien), bukan field hilang.
	if !strings.Contains(w.Body.String(), `"checkout_url":null`) || !strings.Contains(w.Body.String(), `"description":null`) {
		t.Errorf("body = %s", w.Body)
	}
}

func TestCreatePayment_Validation(t *testing.T) {
	app := newTestApp(t)
	_, key, _ := app.seedMerchant(t)
	cases := []struct {
		name, body, code, field string
	}{
		{"amount number JSON", `{"amount":1000}`, "VALIDATION_ERROR", ""},
		{"amount kosong", `{}`, "VALIDATION_ERROR", "amount"},
		{"amount nol", `{"amount":"0"}`, "VALIDATION_ERROR", "amount"},
		{"amount 3 desimal", `{"amount":"1.005"}`, "VALIDATION_ERROR", ""},
		{"expires_in string", `{"amount":"1","expires_in":"300"}`, "", ""},
		{"expires_in pecahan", `{"amount":"1","expires_in":300.5}`, "", ""},
		{"expires_in < 5 menit", `{"amount":"1","expires_in":299}`, "VALIDATION_ERROR", "expires_in"},
		{"callback ftp", `{"amount":"1","callback_url":"ftp://toko.test"}`, "VALIDATION_ERROR", "callback_url"},
		{"deskripsi 256", `{"amount":"1","description":"` + strings.Repeat("a", 256) + `"}`, "VALIDATION_ERROR", "description"},
		{"bukan JSON", `amount=1`, "BAD_REQUEST", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(), tc.body)
			var env struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &env)
			if w.Code != http.StatusBadRequest || (tc.code != "" && env.Error.Code != tc.code) ||
				(tc.field != "" && !strings.HasPrefix(env.Error.Message, tc.field+": ")) {
				t.Fatalf("status %d body %s; want 400 %s %s", w.Code, w.Body, tc.code, tc.field)
			}
		})
	}
	if n := app.ledger.PaymentRequests().Count(); n != 0 {
		t.Errorf("%d invoice tersimpan dari input tidak valid", n)
	}
}

func TestCreatePayment_IdempotencyKey(t *testing.T) {
	app := newTestApp(t)
	_, key, tok := app.seedMerchant(t)
	body := `{"amount":"50000"}`

	t.Run("wajib", func(t *testing.T) {
		if w := postPayment(t, app.router, paymentsAPIPath, key, "", body); w.Code != http.StatusBadRequest {
			t.Fatalf("tanpa Idempotency-Key: status %d", w.Code)
		}
	})

	t.Run("satu scope untuk dua pintu masuk", func(t *testing.T) {
		before := app.ledger.PaymentRequests().Count()
		idem := uuid.NewString()
		first := decodePayment(t, postPayment(t, app.router, paymentsAPIPath, key, idem, body))
		w := postPayment(t, app.router, merchantPaymentsPath, tok, idem, body)
		replay := decodePayment(t, w)
		if w.Header().Get("Idempotent-Replayed") != "true" || replay.Data.PaymentID != first.Data.PaymentID {
			t.Fatalf("retry lewat dashboard bukan replay: replayed=%q id=%s vs %s",
				w.Header().Get("Idempotent-Replayed"), replay.Data.PaymentID, first.Data.PaymentID)
		}
		if n := app.ledger.PaymentRequests().Count() - before; n != 1 {
			t.Errorf("%d invoice dibuat; want 1", n)
		}
		// Payload beda dengan key sama → 422.
		if w := postPayment(t, app.router, paymentsAPIPath, key, idem, `{"amount":"60000"}`); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("payload beda: status %d; want 422", w.Code)
		}
	})

	t.Run("key sama milik merchant lain = operasi lain", func(t *testing.T) {
		_, key2, _ := app.seedMerchant(t)
		idem := uuid.NewString()
		a := decodePayment(t, postPayment(t, app.router, paymentsAPIPath, key, idem, body))
		w := postPayment(t, app.router, paymentsAPIPath, key2, idem, body)
		b := decodePayment(t, w)
		if a.Data.PaymentID == b.Data.PaymentID || a.Data.MerchantID == b.Data.MerchantID || w.Header().Get("Idempotent-Replayed") != "" {
			t.Fatal("merchant kedua menerima invoice merchant pertama")
		}
	})
}

func TestCreatePayment_AccountInactive(t *testing.T) {
	app := newTestApp(t)
	m, key, tok := app.seedMerchant(t)
	app.ledger.SetOwnerActive(m.UserID, false)
	for path, bearer := range map[string]string{paymentsAPIPath: key, merchantPaymentsPath: tok} {
		w := postPayment(t, app.router, path, bearer, uuid.NewString(), `{"amount":"1"}`)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "ACCOUNT_INACTIVE") {
			t.Errorf("%s: status %d body %s; want 403 ACCOUNT_INACTIVE", path, w.Code, w.Body)
		}
	}
	if n := app.ledger.PaymentRequests().Count(); n != 0 {
		t.Errorf("%d invoice tersimpan untuk akun nonaktif", n)
	}
}

func TestCreatePayment_RateLimitSharedAcrossEntrances(t *testing.T) {
	limits := uniformLimits(domain.RateLimit{Limit: 1000, Period: time.Hour})
	limits.PaymentCreate = domain.RateLimit{Limit: 2, Period: time.Hour}
	app := newTestAppWith(t, appOptions{rateLimits: limits})
	_, key, tok := app.seedMerchant(t)
	_, otherKey, _ := app.seedMerchant(t)

	decodePayment(t, postPayment(t, app.router, paymentsAPIPath, key, uuid.NewString(), `{"amount":"1"}`))
	decodePayment(t, postPayment(t, app.router, merchantPaymentsPath, tok, uuid.NewString(), `{"amount":"1"}`))
	// Jatah 2 sudah habis lewat kedua pintu; pindah jalur tidak menambah kuota.
	for path, bearer := range map[string]string{paymentsAPIPath: key, merchantPaymentsPath: tok} {
		if w := postPayment(t, app.router, path, bearer, uuid.NewString(), `{"amount":"1"}`); w.Code != http.StatusTooManyRequests {
			t.Errorf("%s: status %d; want 429", path, w.Code)
		}
	}
	// Per merchant: merchant lain tidak terdampak.
	decodePayment(t, postPayment(t, app.router, paymentsAPIPath, otherKey, uuid.NewString(), `{"amount":"1"}`))
}
