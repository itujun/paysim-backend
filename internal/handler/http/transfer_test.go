package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

const transferPath = "/api/wallet/transfer"

// postTransfer mengirim dengan Idempotency-Key baru (satu aksi = satu key). Untuk retry dengan key
// tertentu pakai postTransferKey.
func postTransfer(t *testing.T, h http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postTransferKey(t, h, token, uuid.NewString(), body)
}

func postTransferKey(t *testing.T, h http.Handler, token, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, transferPath, strings.NewReader(body))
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

func transferBody(to uuid.UUID, amount string) string {
	return `{"to_wallet_id":"` + to.String() + `","amount":` + amount + `}`
}

// seedFunded: user role=user lewat register atomik, lalu saldo diisi lewat jalur tx yang sama.
func (a *testApp) seedFunded(t *testing.T, email string, balance domain.Money) (domain.User, domain.Wallet, string) {
	t.Helper()
	u, tok := a.seedUser(t, email, domain.RoleUser)
	w, err := a.ledger.GetByUserID(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if balance > 0 {
		mutateWallet(t, a, w.ID, func(w *domain.Wallet) error { return w.Credit(balance) })
		w.Balance = balance
	}
	return u, w, tok
}

func (a *testApp) balanceOf(t *testing.T, w domain.Wallet) domain.Money {
	t.Helper()
	got, err := a.ledger.GetByUserID(context.Background(), w.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Balance
}

func TestTransferHandler_Success(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)

	w := postTransfer(t, app.router, budiTok, transferBody(ani.ID, `"25000.50"`))
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	d := decodeData(t, w)
	want := map[string]any{
		"from_wallet_id": budi.ID.String(), "to_wallet_id": ani.ID.String(),
		"amount": "25000.50", "balance_after": "74999.50", "currency": "IDR",
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("data[%s] = %#v; want %#v", k, d[k], v)
		}
	}
	if len(d) != len(want)+1 { // + reference_id; saldo penerima tidak boleh ikut
		t.Errorf("field response = %v; want hanya %v + reference_id", d, want)
	}

	if b, a := app.balanceOf(t, budi), app.balanceOf(t, ani); b != 74_999_50 || a != 25_000_50 {
		t.Errorf("saldo budi=%s ani=%s; want 74999.50 25000.50", b, a)
	}
	// reference_id di response = reference_id kedua entri ledger.
	ref, _ := d["reference_id"].(string)
	for _, wid := range []uuid.UUID{budi.ID, ani.ID} {
		es := app.ledger.EntriesOf(wid)
		if len(es) != 1 || es[0].ReferenceID == nil || es[0].ReferenceID.String() != ref {
			t.Errorf("entri wallet %s = %+v; want 1 entri ref %s", wid, es, ref)
		}
	}
}

// Pengirim selalu pemilik token: field asing di body (from_wallet_id/user_id korban) diabaikan.
func TestTransferHandler_SenderFromTokenOnly(t *testing.T) {
	app := newTestApp(t)
	victimUser, victim, _ := app.seedFunded(t, "korban@mail.com", 50_000_00)
	_, attacker, attackerTok := app.seedFunded(t, "penyerang@mail.com", 0)

	body := `{"from_wallet_id":"` + victim.ID.String() + `","from_user_id":"` + victimUser.ID.String() +
		`","to_wallet_id":"` + attacker.ID.String() + `","amount":"1000.00"}`
	w := postTransfer(t, app.router, attackerTok, body)
	// Pengirim = penyerang sendiri → ditolak sebagai transfer ke diri sendiri; korban tak tersentuh.
	if w.Code != http.StatusUnprocessableEntity || errorCode(t, w) != response.CodeSelfTransfer {
		t.Fatalf("status = %d body=%s; want 422 SELF_TRANSFER", w.Code, w.Body)
	}
	if got := app.balanceOf(t, victim); got != 50_000_00 {
		t.Fatalf("saldo korban berubah jadi %s", got)
	}
}

func TestTransferHandler_AmountFormat(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 100_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)

	cases := []struct {
		name, amount string
		code         string
	}{
		{"number JSON", `150000.05`, response.CodeValidation},
		{"null", `null`, response.CodeValidation},
		{"eksponen", `"1e3"`, response.CodeValidation},
		{"3 desimal", `"0.001"`, response.CodeValidation},
		{"melebihi MaxMoney", `"10000000000000000.00"`, response.CodeValidation},
		{"nol (aturan usecase)", `"0"`, response.CodeValidation},
		{"negatif (aturan usecase)", `"-5"`, response.CodeValidation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := postTransfer(t, app.router, tok, transferBody(ani.ID, c.amount))
			if w.Code != http.StatusBadRequest || errorCode(t, w) != c.code {
				t.Fatalf("status = %d body=%s; want 400 %s", w.Code, w.Body, c.code)
			}
		})
	}
	// amount tidak dikirim sama sekali → 0 → ditolak usecase.
	if w := postTransfer(t, app.router, tok, `{"to_wallet_id":"`+ani.ID.String()+`"}`); w.Code != http.StatusBadRequest {
		t.Errorf("tanpa amount: status = %d", w.Code)
	}
	if got := app.balanceOf(t, ani); got != 0 {
		t.Errorf("saldo ani = %s; want 0 (semua request ditolak)", got)
	}
}

func TestTransferHandler_BadShape(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 100_00)
	cases := map[string]struct {
		body string
		code string
	}{
		"bukan JSON":         {`nope`, response.CodeBadRequest},
		"UUID tidak valid":   {`{"to_wallet_id":"123","amount":"1.00"}`, response.CodeBadRequest},
		"tujuan tidak diisi": {`{"amount":"1.00"}`, response.CodeValidation},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := postTransfer(t, app.router, tok, c.body)
			if w.Code != http.StatusBadRequest || errorCode(t, w) != c.code {
				t.Fatalf("status = %d body=%s; want 400 %s", w.Code, w.Body, c.code)
			}
		})
	}
}

func TestTransferHandler_BusinessErrors(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 10_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", domain.MaxMoney-1)
	_, citra, _ := app.seedFunded(t, "citra@mail.com", 0)

	cases := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"saldo kurang", transferBody(citra.ID, `"10.01"`), http.StatusUnprocessableEntity, response.CodeInsufficientBalance},
		{"ke diri sendiri", transferBody(budi.ID, `"1.00"`), http.StatusUnprocessableEntity, response.CodeSelfTransfer},
		{"saldo tujuan melewati batas", transferBody(ani.ID, `"0.02"`), http.StatusUnprocessableEntity, response.CodeBalanceLimitExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := postTransfer(t, app.router, budiTok, c.body)
			if w.Code != c.status || errorCode(t, w) != c.code {
				t.Fatalf("status = %d body=%s; want %d %s", w.Code, w.Body, c.status, c.code)
			}
		})
	}
	if got := app.balanceOf(t, budi); got != 10_00 {
		t.Errorf("saldo budi = %s; want 10.00 (semua gagal → rollback)", got)
	}
	for _, w := range []domain.Wallet{budi, ani, citra} {
		if n := len(app.ledger.EntriesOf(w.ID)); n != 0 {
			t.Errorf("wallet %s punya %d entri; want 0", w.ID, n)
		}
	}
}

// Anti-enumerasi: tujuan tidak ada vs tujuan nonaktif → status, header relevan, dan body IDENTIK byte demi byte.
func TestTransferHandler_MissingAndInactiveRecipientIdentical(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 10_00)
	aniUser, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	aniUser.IsActive = false
	app.users.Update(aniUser)

	missing := postTransfer(t, app.router, tok, transferBody(uuid.Must(uuid.NewV7()), `"1.00"`))
	inactive := postTransfer(t, app.router, tok, transferBody(ani.ID, `"1.00"`))

	if missing.Code != http.StatusNotFound || errorCode(t, missing) != response.CodeRecipientNotFound {
		t.Fatalf("tidak ada: status = %d body=%s; want 404 RECIPIENT_NOT_FOUND", missing.Code, missing.Body)
	}
	if inactive.Code != missing.Code || inactive.Body.String() != missing.Body.String() ||
		inactive.Header().Get("Content-Type") != missing.Header().Get("Content-Type") {
		t.Fatalf("respons berbeda:\n tidak ada: %d %s\n nonaktif:  %d %s", missing.Code, missing.Body, inactive.Code, inactive.Body)
	}
}

func TestTransferHandler_InactiveSender(t *testing.T) {
	app := newTestApp(t)
	budiUser, _, tok := app.seedFunded(t, "budi@mail.com", 10_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	budiUser.IsActive = false
	app.users.Update(budiUser) // access token masih sah (stateless), usecase yang menolak

	w := postTransfer(t, app.router, tok, transferBody(ani.ID, `"1.00"`))
	if w.Code != http.StatusForbidden || errorCode(t, w) != response.CodeAccountInactive {
		t.Fatalf("status = %d body=%s; want 403 ACCOUNT_INACTIVE", w.Code, w.Body)
	}
	if got := app.balanceOf(t, ani); got != 0 {
		t.Errorf("saldo ani = %s; want 0", got)
	}
}

func TestTransferHandler_AccessDenied(t *testing.T) {
	app := newTestApp(t)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	_, merchantTok := app.seedUser(t, "toko@mail.com", domain.RoleMerchant)
	_, adminTok := app.seedUser(t, "admin@mail.com", domain.RoleAdmin)

	cases := []struct {
		name, token string
		status      int
		code        string
	}{
		{"tanpa token", "", http.StatusUnauthorized, response.CodeUnauthorized},
		{"merchant", merchantTok, http.StatusForbidden, response.CodeForbidden},
		{"admin", adminTok, http.StatusForbidden, response.CodeForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := postTransfer(t, app.router, c.token, transferBody(ani.ID, `"1.00"`))
			if w.Code != c.status || errorCode(t, w) != c.code {
				t.Fatalf("status = %d body=%s; want %d %s", w.Code, w.Body, c.status, c.code)
			}
		})
	}
}

// User tanpa wallet (inkonsistensi data) → 500 generik, bukan 404 RECIPIENT_NOT_FOUND.
func TestTransferHandler_SenderWithoutWalletIsInternal(t *testing.T) {
	app := newTestApp(t)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	tok, _, err := app.tokens.Issue(uuid.Must(uuid.NewV7()), string(domain.RoleUser))
	if err != nil {
		t.Fatal(err)
	}
	w := postTransfer(t, app.router, tok, transferBody(ani.ID, `"1.00"`))
	if w.Code != http.StatusInternalServerError || errorCode(t, w) != response.CodeInternal {
		t.Fatalf("status = %d body=%s; want 500 INTERNAL_ERROR", w.Code, w.Body)
	}
}
