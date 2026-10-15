package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const balancePath = "/api/wallet/balance"

// seedUser membuat user lewat repository (register atomik → wallet di Ledger) dan access token-nya.
func (a *testApp) seedUser(t *testing.T, email string, role domain.Role) (domain.User, string) {
	t.Helper()
	u := domain.User{Email: email, PasswordHash: "x", Role: role}
	var err error
	if role == domain.RoleMerchant {
		err = a.users.CreateWithMerchant(context.Background(), &u, &domain.Merchant{BusinessName: "Toko"})
	} else {
		err = a.users.CreateWithWallet(context.Background(), &u)
	}
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := a.tokens.Issue(u.ID, string(role))
	if err != nil {
		t.Fatal(err)
	}
	return u, tok
}

func getBalance(t *testing.T, h http.Handler, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, balancePath, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// balanceBody: field mentah (any) agar TIPE JSON ikut diuji — balance wajib string, bukan number.
type balanceBody struct {
	Data map[string]any `json:"data"`
}

func decodeBalance(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var b balanceBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || b.Data == nil {
		t.Fatalf("body bukan envelope {data}: %s", w.Body)
	}
	return b.Data
}

// mutateWallet mengubah saldo lewat jalur yang sama dengan transfer/top-up kelak:
// WithinTx → LockByIDs → Debit/Credit → UpdateBalance.
func mutateWallet(t *testing.T, a *testApp, walletID uuid.UUID, op func(*domain.Wallet) error) {
	t.Helper()
	err := a.ledger.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		ws, err := r.Wallets.LockByIDs(ctx, walletID)
		if err != nil {
			return err
		}
		if err := op(&ws[0]); err != nil {
			return err
		}
		return r.Wallets.UpdateBalance(ctx, walletID, ws[0].Balance)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBalanceHandler_Success(t *testing.T) {
	app := newTestApp(t)
	u, tok := app.seedUser(t, "budi@mail.com", domain.RoleUser)
	w0, err := app.ledger.GetByUserID(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}

	w := getBalance(t, app.router, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	d := decodeBalance(t, w)
	if d["wallet_id"] != w0.ID.String() || d["balance"] != "0.00" || d["currency"] != "IDR" {
		t.Errorf("data = %v", d)
	}
	if ts, _ := d["updated_at"].(string); !strings.HasSuffix(ts, "Z") {
		t.Errorf("updated_at = %q, want UTC (akhiran Z)", ts)
	}
}

// Saldo dibaca langsung dari store (tanpa cache): perubahan lewat transaksi langsung terlihat.
func TestBalanceHandler_ReflectsLedgerChanges(t *testing.T) {
	app := newTestApp(t)
	u, tok := app.seedUser(t, "budi@mail.com", domain.RoleUser)
	wallet, _ := app.ledger.GetByUserID(context.Background(), u.ID)

	mutateWallet(t, app, wallet.ID, func(w *domain.Wallet) error { return w.Credit(150_000_00) })
	if got := decodeBalance(t, getBalance(t, app.router, tok))["balance"]; got != "150000.00" {
		t.Fatalf("balance setelah credit = %v, want \"150000.00\"", got)
	}

	mutateWallet(t, app, wallet.ID, func(w *domain.Wallet) error { return w.Debit(49_999_95) })
	if got := decodeBalance(t, getBalance(t, app.router, tok))["balance"]; got != "100000.05" {
		t.Fatalf("balance setelah debit = %v, want \"100000.05\"", got)
	}
}

// Setiap user hanya melihat wallet-nya sendiri — identitas dari token, bukan input klien.
func TestBalanceHandler_OwnWalletOnly(t *testing.T) {
	app := newTestApp(t)
	budi, budiTok := app.seedUser(t, "budi@mail.com", domain.RoleUser)
	_, aniTok := app.seedUser(t, "ani@mail.com", domain.RoleUser)
	budiWallet, _ := app.ledger.GetByUserID(context.Background(), budi.ID)

	// Parameter query asing diabaikan: tidak ada jalan meminta wallet orang lain.
	req := httptest.NewRequest(http.MethodGet, balancePath+"?user_id="+budi.ID.String()+"&wallet_id="+budiWallet.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+aniTok)
	w := httptest.NewRecorder()
	app.router.ServeHTTP(w, req)

	if got := decodeBalance(t, w)["wallet_id"]; got == budiWallet.ID.String() {
		t.Fatal("ani mendapat wallet budi (IDOR)")
	}
	if got := decodeBalance(t, getBalance(t, app.router, budiTok))["wallet_id"]; got != budiWallet.ID.String() {
		t.Errorf("wallet_id budi = %v, want %s", got, budiWallet.ID)
	}
}

func TestBalanceHandler_AccessDenied(t *testing.T) {
	app := newTestApp(t)
	_, merchantTok := app.seedUser(t, "toko@mail.com", domain.RoleMerchant)
	_, adminTok := app.seedUser(t, "admin@mail.com", domain.RoleAdmin)

	cases := []struct {
		name, token string
		status      int
		code        string
	}{
		{"tanpa token", "", http.StatusUnauthorized, response.CodeUnauthorized},
		{"token palsu", "bukan.jwt.sah", http.StatusUnauthorized, response.CodeUnauthorized},
		{"merchant", merchantTok, http.StatusForbidden, response.CodeForbidden},
		{"admin", adminTok, http.StatusForbidden, response.CodeForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := getBalance(t, app.router, c.token)
			if w.Code != c.status || errorCode(t, w) != c.code {
				t.Fatalf("status = %d code = %s, want %d %s", w.Code, errorCode(t, w), c.status, c.code)
			}
		})
	}
}

// User ber-role user tanpa wallet = inkonsistensi data → 500 generik (detail hanya di log), bukan 404.
func TestBalanceHandler_MissingWalletIsInternalError(t *testing.T) {
	app := newTestApp(t)
	tok, _, err := app.tokens.Issue(uuid.Must(uuid.NewV7()), string(domain.RoleUser)) // user tanpa wallet
	if err != nil {
		t.Fatal(err)
	}
	w := getBalance(t, app.router, tok)
	if w.Code != http.StatusInternalServerError || errorCode(t, w) != response.CodeInternal {
		t.Fatalf("status = %d body=%s, want 500 INTERNAL_ERROR", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "wallet") {
		t.Errorf("detail internal bocor ke client: %s", w.Body)
	}
}
