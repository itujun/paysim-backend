package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/middleware"
)

// Idempotency-Key end-to-end: router + middleware + usecase asli, Redis diganti store memory.

func assertReplay(t *testing.T, first, again *httptest.ResponseRecorder, wantReplayHeader bool) {
	t.Helper()
	if again.Code != first.Code || again.Body.String() != first.Body.String() {
		t.Fatalf("retry: %d %s; want identik %d %s", again.Code, again.Body, first.Code, first.Body)
	}
	if got := again.Header().Get(middleware.HeaderIdempotentReplayed) == "true"; got != wantReplayHeader {
		t.Errorf("Idempotent-Replayed = %v; want %v", got, wantReplayHeader)
	}
}

func TestTransferIdempotency_HeaderRequired(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	w := postTransferKey(t, app.router, tok, "", transferBody(ani.ID, `"1000"`))
	if w.Code != http.StatusBadRequest || errorCode(t, w) != response.CodeValidation {
		t.Fatalf("tanpa header: %d %s; want 400 VALIDATION_ERROR", w.Code, w.Body)
	}
	if app.balanceOf(t, budi) != 100_000_00 {
		t.Error("transfer tanpa Idempotency-Key tetap memindahkan saldo")
	}
}

func TestTransferIdempotency_RetryDoesNotDoubleSpend(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	key, body := uuid.NewString(), transferBody(ani.ID, `"25000"`)

	first := postTransferKey(t, app.router, tok, key, body)
	if first.Code != http.StatusCreated {
		t.Fatalf("transfer: %d %s", first.Code, first.Body)
	}
	assertReplay(t, first, postTransferKey(t, app.router, tok, key, body), true)

	// Redis kehilangan state setelah COMMIT → backstop reference_id di DB: body tetap identik
	// (reference_id & balance_after asli), tanpa debit kedua.
	app.idem.Flush()
	assertReplay(t, first, postTransferKey(t, app.router, tok, key, body), false)
	// Hasil backstop disimpan lagi → retry berikutnya kembali diputar ulang dari store.
	assertReplay(t, first, postTransferKey(t, app.router, tok, key, body), true)

	if got := app.balanceOf(t, budi); got != 75_000_00 {
		t.Errorf("saldo pengirim = %s; want 75000.00 (debit sekali)", got)
	}
	if n := len(app.ledger.EntriesOf(budi.ID)); n != 1 {
		t.Errorf("entri ledger pengirim = %d; want 1", n)
	}
}

func TestTransferIdempotency_KeyReusedWithDifferentPayload(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	key := uuid.NewString()
	if w := postTransferKey(t, app.router, tok, key, transferBody(ani.ID, `"25000"`)); w.Code != http.StatusCreated {
		t.Fatalf("transfer: %d %s", w.Code, w.Body)
	}
	for name, flush := range map[string]bool{"dari store": false, "dari backstop DB (store hilang)": true} {
		t.Run(name, func(t *testing.T) {
			if flush {
				app.idem.Flush()
			}
			w := postTransferKey(t, app.router, tok, key, transferBody(ani.ID, `"30000"`))
			if w.Code != http.StatusUnprocessableEntity || errorCode(t, w) != response.CodeIdempotencyKeyReused {
				t.Fatalf("payload beda: %d %s; want 422 IDEMPOTENCY_KEY_REUSED", w.Code, w.Body)
			}
		})
	}
	if got := app.balanceOf(t, budi); got != 75_000_00 {
		t.Errorf("saldo = %s; want 75000.00", got)
	}
}

// 422 deterministik ikut disimpan: retry dengan key sama tetap 422 walau saldo sudah diisi —
// aksi baru butuh key baru.
func TestTransferIdempotency_BusinessRejectionReplayed(t *testing.T) {
	app := newTestApp(t)
	_, budi, tok := app.seedFunded(t, "budi@mail.com", 1_000_00)
	_, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	key, body := uuid.NewString(), transferBody(ani.ID, `"5000"`)
	first := postTransferKey(t, app.router, tok, key, body)
	if first.Code != http.StatusUnprocessableEntity || errorCode(t, first) != response.CodeInsufficientBalance {
		t.Fatalf("transfer: %d %s; want 422 INSUFFICIENT_BALANCE", first.Code, first.Body)
	}
	mutateWallet(t, app, budi.ID, func(w *domain.Wallet) error { return w.Credit(10_000_00) })
	assertReplay(t, first, postTransferKey(t, app.router, tok, key, body), true)
	if w := postTransferKey(t, app.router, tok, uuid.NewString(), body); w.Code != http.StatusCreated {
		t.Errorf("key baru setelah saldo diisi: %d; want 201", w.Code)
	}
}

// 404 tidak disimpan: kondisi (penerima nonaktif) bisa berubah, retry dengan key sama diproses ulang.
func TestTransferIdempotency_NonDeterministicNotStored(t *testing.T) {
	app := newTestApp(t)
	_, _, tok := app.seedFunded(t, "budi@mail.com", 10_000_00)
	aniUser, ani, _ := app.seedFunded(t, "ani@mail.com", 0)
	app.ledger.SetOwnerActive(aniUser.ID, false)
	key, body := uuid.NewString(), transferBody(ani.ID, `"1000"`)
	if w := postTransferKey(t, app.router, tok, key, body); w.Code != http.StatusNotFound {
		t.Fatalf("penerima nonaktif: %d; want 404", w.Code)
	}
	app.ledger.SetOwnerActive(aniUser.ID, true)
	if w := postTransferKey(t, app.router, tok, key, body); w.Code != http.StatusCreated {
		t.Fatalf("retry setelah penerima aktif: %d %s; want 201", w.Code, w.Body)
	}
}

// Key sama milik user lain / endpoint lain = operasi terpisah (tidak ada response yang bocor).
func TestIdempotency_KeyScopedPerUserAndEndpoint(t *testing.T) {
	app := newTestApp(t)
	_, budi, budiTok := app.seedFunded(t, "budi@mail.com", 100_000_00)
	_, ani, aniTok := app.seedFunded(t, "ani@mail.com", 100_000_00)
	key := uuid.NewString()
	wb := postTransferKey(t, app.router, budiTok, key, transferBody(ani.ID, `"1000"`))
	wa := postTransferKey(t, app.router, aniTok, key, transferBody(budi.ID, `"1000"`))
	ws := postSimulateKey(t, app.router, budiTok, key, `{"amount":"50000"}`)
	for name, w := range map[string]*httptest.ResponseRecorder{"budi transfer": wb, "ani transfer": wa, "budi simulasi": ws} {
		if w.Code != http.StatusCreated || w.Header().Get(middleware.HeaderIdempotentReplayed) != "" {
			t.Errorf("%s: %d replay=%q; want 201 baru", name, w.Code, w.Header().Get(middleware.HeaderIdempotentReplayed))
		}
	}
	if decodeData(t, wb)["reference_id"] == decodeData(t, wa)["reference_id"] {
		t.Error("reference_id dua user dengan key sama identik")
	}
	if got := app.balanceOf(t, budi); got != 100_000_00-1_000_00+1_000_00+50_000_00 {
		t.Errorf("saldo budi = %s", got)
	}
}

func TestSimulateIdempotency_RetryDoesNotDoubleCredit(t *testing.T) {
	app := newTestApp(t)
	_, w, tok := app.seedFunded(t, "budi@mail.com", 0)
	key, body := uuid.NewString(), `{"amount":"50000"}`

	if r := postSimulateKey(t, app.router, tok, "", body); r.Code != http.StatusBadRequest {
		t.Fatalf("tanpa header: %d; want 400", r.Code)
	}
	first := postSimulateKey(t, app.router, tok, key, body)
	if first.Code != http.StatusCreated {
		t.Fatalf("simulasi: %d %s", first.Code, first.Body)
	}
	assertReplay(t, first, postSimulateKey(t, app.router, tok, key, body), true)
	app.idem.Flush()
	assertReplay(t, first, postSimulateKey(t, app.router, tok, key, body), false) // backstop order_id

	app.idem.Flush()
	if r := postSimulateKey(t, app.router, tok, key, `{"amount":"60000"}`); r.Code != http.StatusUnprocessableEntity ||
		errorCode(t, r) != response.CodeIdempotencyKeyReused {
		t.Fatalf("payload beda (backstop): %d %s; want 422 IDEMPOTENCY_KEY_REUSED", r.Code, r.Body)
	}
	if got := app.balanceOf(t, w); got != 50_000_00 || len(app.ledger.Topups().All()) != 1 {
		t.Errorf("saldo=%s topups=%d; want 50000.00 / 1", got, len(app.ledger.Topups().All()))
	}
}
