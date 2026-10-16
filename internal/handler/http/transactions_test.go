package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const transactionsPath = "/api/wallet/transactions"

type listBody struct {
	Data []map[string]any `json:"data"`
	Meta struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"meta"`
}

func getTransactions(t *testing.T, h http.Handler, token string, q url.Values) (*httptest.ResponseRecorder, listBody) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, transactionsPath+"?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var b listBody
	if w.Code == http.StatusOK {
		dec := json.NewDecoder(strings.NewReader(w.Body.String()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil || b.Data == nil {
			t.Fatalf("body bukan {data:[...], meta}: %v %s", err, w.Body)
		}
	}
	return w, b
}

func TestListTransactionsHandler_ShapeAndCounterparty(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, aniTok := app.seedFunded(t, "ani@mail.com", 0)
	if w := postTransfer(t, app.router, budiTok, transferBody(ani.ID, `"25000.50"`)); w.Code != http.StatusCreated {
		t.Fatalf("transfer: %d %s", w.Code, w.Body)
	}

	w, b := getTransactions(t, app.router, aniTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if !strings.Contains(w.Body.String(), `"next_cursor":null`) {
		t.Errorf("next_cursor halaman terakhir harus null eksplisit: %s", w.Body)
	}
	if len(b.Data) != 1 {
		t.Fatalf("data = %v", b.Data)
	}
	it := b.Data[0]
	want := map[string]any{
		"type": "transfer_in", "direction": "credit", "amount": "25000.50", "balance_after": "25000.50",
		"counterparty_wallet_id": budi.ID.String(),
	}
	for k, v := range want {
		if it[k] != v {
			t.Errorf("%s = %#v; want %#v", k, it[k], v)
		}
	}
	if ts, _ := it["created_at"].(string); !strings.HasSuffix(ts, "Z") {
		t.Errorf("created_at = %v; want UTC", it["created_at"])
	}
	if len(it) != len(want)+3 { // + id, reference_id, created_at
		t.Errorf("field item = %v", it)
	}

	// Sisi pengirim: debit, lawan = ani, reference_id sama dengan sisi penerima.
	_, b2 := getTransactions(t, app.router, budiTok, url.Values{"type": {"transfer_out"}})
	if len(b2.Data) != 1 || b2.Data[0]["direction"] != "debit" || b2.Data[0]["counterparty_wallet_id"] != ani.ID.String() ||
		b2.Data[0]["reference_id"] != it["reference_id"] {
		t.Errorf("sisi pengirim = %v", b2.Data)
	}
}

func TestListTransactionsHandler_PaginationAndEmpty(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 0)

	w, b := getTransactions(t, app.router, tok, nil)
	if w.Code != http.StatusOK || len(b.Data) != 0 || b.Meta.NextCursor != nil || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Fatalf("riwayat kosong: %d %s", w.Code, w.Body)
	}

	for range 5 {
		if w := postSimulate(t, app.router, tok, `{"amount":"10000"}`); w.Code != http.StatusCreated {
			t.Fatalf("simulasi: %d %s", w.Code, w.Body)
		}
	}
	seen := map[string]bool{}
	q := url.Values{"limit": {"2"}}
	pages := 0
	for {
		pages++
		_, b := getTransactions(t, app.router, tok, q)
		for _, it := range b.Data {
			id := it["id"].(string)
			if seen[id] {
				t.Fatalf("entri %s muncul dua kali", id)
			}
			seen[id] = true
		}
		if b.Meta.NextCursor == nil {
			break
		}
		q.Set("cursor", *b.Meta.NextCursor)
	}
	if len(seen) != 5 || pages != 3 {
		t.Errorf("%d entri dalam %d halaman; want 5 dalam 3", len(seen), pages)
	}
}

// type boleh berulang (OR); setiap nilai dipakai, bukan hanya yang pertama.
func TestListTransactionsHandler_RepeatedType(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, aniTok := app.seedFunded(t, "ani@mail.com", 0)
	for _, w := range []*httptest.ResponseRecorder{
		postTransfer(t, app.router, budiTok, transferBody(ani.ID, `"10000"`)),
		postTransfer(t, app.router, aniTok, transferBody(budi.ID, `"1000"`)),
		postSimulate(t, app.router, aniTok, `{"amount":"10000"}`),
	} {
		if w.Code != http.StatusCreated {
			t.Fatalf("setup: %d %s", w.Code, w.Body)
		}
	}
	_, b := getTransactions(t, app.router, aniTok, url.Values{"type": {"transfer_in", "topup_simulated"}})
	got := map[any]int{}
	for _, it := range b.Data {
		got[it["type"]]++
	}
	if len(b.Data) != 2 || got["transfer_in"] != 1 || got["topup_simulated"] != 1 {
		t.Errorf("type berulang = %v; want transfer_in + topup_simulated", got)
	}
}

// Identitas hanya dari token: wallet_id/user_id di query diabaikan.
func TestListTransactionsHandler_IgnoresForeignIDsInQuery(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 0)
	_, _, aniTok := app.seedFunded(t, "ani@mail.com", 0)
	if w := postSimulate(t, app.router, budiTok, `{"amount":"10000"}`); w.Code != http.StatusCreated {
		t.Fatal(w.Body)
	}
	_, b := getTransactions(t, app.router, aniTok, url.Values{"wallet_id": {budi.ID.String()}, "user_id": {budi.UserID.String()}})
	if len(b.Data) != 0 {
		t.Errorf("riwayat budi bocor ke ani: %v", b.Data)
	}
}

func TestListTransactionsHandler_InvalidQuery(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 0)
	for name, q := range map[string]url.Values{
		"limit bukan angka":  {"limit": {"abc"}},
		"limit 0":            {"limit": {"0"}},
		"limit > maks":       {"limit": {"101"}},
		"type tidak dikenal": {"type": {"bonus"}},
		"type merchant":      {"type": {string(domain.TransactionPaymentIn)}},
		"from tanggal saja":  {"from": {"2026-10-01"}},
		"from tanpa zona":    {"from": {"2026-10-01T00:00:00"}},
		"to rusak":           {"to": {"kemarin"}},
		"from >= to":         {"from": {"2026-10-02T00:00:00+07:00"}, "to": {"2026-10-01T17:00:00Z"}},
		"cursor rusak":       {"cursor": {"bukan-cursor"}},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := getTransactions(t, app.router, tok, q)
			if w.Code != http.StatusBadRequest || errorCode(t, w) != response.CodeValidation {
				t.Errorf("status=%d body=%s; want 400 VALIDATION_ERROR", w.Code, w.Body)
			}
		})
	}
	// Offset berbeda tetapi instan sama → from == to → ditolak; from < to dengan offset → sah.
	if w, _ := getTransactions(t, app.router, tok, url.Values{"from": {"2026-10-01T00:00:00+07:00"}, "to": {"2026-10-01T00:00:00Z"}}); w.Code != http.StatusOK {
		t.Errorf("rentang sah dengan offset: %d %s", w.Code, w.Body)
	}
}
