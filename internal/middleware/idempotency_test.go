package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

const idemTestEndpoint = "test.mutate"

// idemHarness: router dengan Recovery → principal palsu (header X-User) → Idempotency → handler
// yang menghitung eksekusi dan membalas status dari query ?code= (default 201).
type idemHarness struct {
	router *gin.Engine
	store  domain.IdempotencyStore
	calls  atomic.Int32
	errs   []string // c.Errors per request (dicatat Logger di production)
	hook   func(c *gin.Context)
}

func newIdemHarness(t *testing.T, store domain.IdempotencyStore) *idemHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := &idemHarness{store: store}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Next()
		if len(c.Errors) > 0 {
			h.errs = append(h.errs, c.Errors.String())
		}
	}, Recovery(zap.NewNop()))
	r.Use(func(c *gin.Context) {
		if u := c.GetHeader("X-User"); u != "" {
			c.Set(principalKey, Principal{UserID: uuid.MustParse(u), Role: domain.RoleUser})
		}
	})
	cfg := IdempotencyConfig{Store: store, ProcessingTTL: time.Minute, CompletedTTL: time.Hour}
	r.POST("/mutate", Idempotency(cfg, idemTestEndpoint), func(c *gin.Context) {
		n := h.calls.Add(1)
		if h.hook != nil {
			h.hook(c)
			if c.IsAborted() {
				return
			}
		}
		ref, _ := IdempotencyReference(c)
		var body map[string]any
		_ = c.ShouldBindJSON(&body)
		code := http.StatusCreated
		if q := c.Query("code"); q != "" {
			code, _ = strconv.Atoi(q)
		}
		c.JSON(code, gin.H{"n": n, "ref": ref, "body": body})
	})
	h.router = r
	return h
}

func (h *idemHarness) send(t *testing.T, user uuid.UUID, key, body, query string) *httptest.ResponseRecorder {
	t.Helper()
	return h.sendCtx(t, context.Background(), user, key, body, query)
}

func (h *idemHarness) sendCtx(t *testing.T, ctx context.Context, user uuid.UUID, key, body, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mutate"+query, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user != uuid.Nil {
		req.Header.Set("X-User", user.String())
	}
	if key != "\x00none" {
		req.Header.Set(HeaderIdempotencyKey, key)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

const amountBody = `{"to":"w1","amount":"100.00"}`

func TestIdempotency_HeaderValidation(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	for name, key := range map[string]string{
		"tanpa header":     "\x00none",
		"kosong":           "",
		"256 karakter":     strings.Repeat("a", 256),
		"spasi":            "kunci dengan spasi",
		"non-ASCII":        "kunci-é",
		"karakter kontrol": "kunci\x01",
	} {
		t.Run(name, func(t *testing.T) {
			h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
			w := h.send(t, user, key, amountBody, "")
			if w.Code != http.StatusBadRequest || errCode(w) != response.CodeValidation || h.calls.Load() != 0 {
				t.Fatalf("status=%d code=%s calls=%d; want 400 VALIDATION_ERROR tanpa eksekusi", w.Code, errCode(w), h.calls.Load())
			}
		})
	}
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	if w := h.send(t, user, strings.Repeat("~", 255), amountBody, ""); w.Code != http.StatusCreated {
		t.Errorf("key 255 karakter ASCII terlihat: status %d; want 201", w.Code)
	}
}

func TestIdempotency_ReplaysCompletedResponse(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
	first := h.send(t, user, key, amountBody, "")
	// Body sama secara makna, beda spasi & urutan key → hash kanonik sama → replay.
	second := h.send(t, user, key, "{ \"amount\" : \"100.00\",\n \"to\":\"w1\" }", "")
	if first.Code != http.StatusCreated || second.Code != http.StatusCreated || h.calls.Load() != 1 {
		t.Fatalf("status %d/%d, eksekusi %d; want 201/201 dan handler sekali", first.Code, second.Code, h.calls.Load())
	}
	if second.Body.String() != first.Body.String() {
		t.Errorf("body replay = %s; want identik %s", second.Body, first.Body)
	}
	if second.Header().Get(HeaderIdempotentReplayed) != "true" || first.Header().Get(HeaderIdempotentReplayed) != "" {
		t.Errorf("Idempotent-Replayed pertama=%q kedua=%q; want \"\" dan true",
			first.Header().Get(HeaderIdempotentReplayed), second.Header().Get(HeaderIdempotentReplayed))
	}
	if second.Header().Get("Content-Type") != first.Header().Get("Content-Type") || second.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("header replay: Content-Type=%q Cache-Control=%q", second.Header().Get("Content-Type"), second.Header().Get("Cache-Control"))
	}
}

func TestIdempotency_PayloadMismatch(t *testing.T) {
	user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
	t.Run("setelah completed", func(t *testing.T) {
		h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
		h.send(t, user, key, amountBody, "")
		w := h.send(t, user, key, `{"to":"w1","amount":"999.00"}`, "")
		if w.Code != http.StatusUnprocessableEntity || errCode(w) != response.CodeIdempotencyKeyReused || h.calls.Load() != 1 {
			t.Fatalf("status=%d code=%s calls=%d; want 422 IDEMPOTENCY_KEY_REUSED", w.Code, errCode(w), h.calls.Load())
		}
	})
	// Payload beda dicek lebih dulu dari status: klien tahu kesalahannya, bukan disuruh menunggu.
	t.Run("saat masih processing", func(t *testing.T) {
		store := memory.NewIdempotencyStore(nil)
		h := newIdemHarness(t, store)
		sc := domain.IdempotencyScope{UserID: user, Endpoint: idemTestEndpoint, Key: key}
		if _, _, err := store.Begin(context.Background(), sc, requestHash(nil, []byte(amountBody)), time.Minute); err != nil {
			t.Fatal(err)
		}
		if w := h.send(t, user, key, `{"amount":"1.00"}`, ""); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status %d; want 422", w.Code)
		}
		if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusConflict || errCode(w) != response.CodeIdempotencyInProgress {
			t.Fatalf("payload sama saat processing: status %d code %s; want 409 IDEMPOTENCY_IN_PROGRESS", w.Code, errCode(w))
		}
		if h.calls.Load() != 0 {
			t.Error("handler dieksekusi padahal key sedang diproses request lain")
		}
	})
}

// Request kedua tiba saat yang pertama masih di dalam handler (overlap dipaksa channel).
func TestIdempotency_ConcurrentSameKeyConflicts(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
	entered, release := make(chan struct{}), make(chan struct{})
	h.hook = func(*gin.Context) {
		if h.calls.Load() == 1 {
			close(entered)
			<-release
		}
	}
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- h.send(t, user, key, amountBody, "") }()
	<-entered
	if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusConflict {
		t.Errorf("request kedua saat pertama berjalan: status %d; want 409", w.Code)
	}
	close(release)
	first := <-done
	if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusCreated || w.Body.String() != first.Body.String() {
		t.Errorf("setelah selesai: status %d body %s; want replay %s", w.Code, w.Body, first.Body)
	}
	if h.calls.Load() != 1 {
		t.Errorf("eksekusi handler = %d; want 1", h.calls.Load())
	}
}

func TestIdempotency_OnlyDeterministicResultsStored(t *testing.T) {
	for _, tc := range []struct {
		code   int
		stored bool
	}{
		{200, true}, {201, true}, {422, true},
		{400, false}, {403, false}, {404, false}, {409, false}, {499, false}, {500, false}, {503, false},
	} {
		t.Run(strconv.Itoa(tc.code), func(t *testing.T) {
			h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
			user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
			q := "?code=" + strconv.Itoa(tc.code)
			if w := h.send(t, user, key, amountBody, q); w.Code != tc.code {
				t.Fatalf("status pertama %d; want %d", w.Code, tc.code)
			}
			second := h.send(t, user, key, amountBody, q)
			wantCalls := map[bool]int32{true: 1, false: 2}[tc.stored]
			if h.calls.Load() != wantCalls || (second.Header().Get(HeaderIdempotentReplayed) == "true") != tc.stored {
				t.Fatalf("eksekusi = %d, replay=%q; want %d (disimpan=%v)", h.calls.Load(), second.Header().Get(HeaderIdempotentReplayed), wantCalls, tc.stored)
			}
		})
	}
}

func TestIdempotency_PanicReleasesKey(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	h.hook = func(*gin.Context) {
		if h.calls.Load() == 1 {
			panic("boom")
		}
	}
	user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
	if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("status panic = %d; want 500", w.Code)
	}
	if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusCreated || h.calls.Load() != 2 {
		t.Fatalf("retry setelah panic: status %d, eksekusi %d; want 201 dan handler jalan lagi (bukan 409 sampai TTL)", w.Code, h.calls.Load())
	}
}

// Client pergi (ctx batal, 499): key tetap dilepas lewat ctx terpisah.
func TestIdempotency_ClientGoneStillReleases(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	ctx, cancel := context.WithCancel(context.Background())
	h.hook = func(c *gin.Context) {
		if h.calls.Load() == 1 {
			cancel()
			response.ContextError(c, context.Canceled)
		}
	}
	user, key := uuid.Must(uuid.NewV7()), uuid.NewString()
	if w := h.sendCtx(t, ctx, user, key, amountBody, ""); w.Code != response.StatusClientClosedRequest {
		t.Fatalf("status = %d; want 499", w.Code)
	}
	if w := h.send(t, user, key, amountBody, ""); w.Code != http.StatusCreated || len(h.errs) != 0 {
		t.Fatalf("retry: status %d errs %v; want 201 tanpa error release", w.Code, h.errs)
	}
}

func TestIdempotency_ScopedPerUserAndDeterministicReference(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	a, b, key := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.NewString()
	refOf := func(w *httptest.ResponseRecorder) string {
		var out struct{ Ref string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.Ref
	}
	wa := h.send(t, a, key, amountBody, "?code=503") // tidak disimpan → retry dieksekusi ulang
	wa2 := h.send(t, a, key, amountBody, "")
	wb := h.send(t, b, key, amountBody, "")
	if h.calls.Load() != 3 || wb.Header().Get(HeaderIdempotentReplayed) != "" {
		t.Fatalf("eksekusi = %d; want 3 (user B dengan key sama tidak boleh menerima response A)", h.calls.Load())
	}
	want := domain.IdempotencyScope{UserID: a, Endpoint: idemTestEndpoint, Key: key}.Reference().String()
	if refOf(wa) != want || refOf(wa2) != want {
		t.Errorf("reference A = %s / %s; want %s (deterministik lintas retry)", refOf(wa), refOf(wa2), want)
	}
	if refOf(wb) == want {
		t.Error("reference user B sama dengan user A")
	}
}

// failingStore: Begin/Complete/Release bisa digagalkan per method.
type failingStore struct {
	domain.IdempotencyStore
	begin, complete error
}

func (f failingStore) Begin(ctx context.Context, s domain.IdempotencyScope, h string, ttl time.Duration) (string, *domain.IdempotencyRecord, error) {
	if f.begin != nil {
		return "", nil, f.begin
	}
	return f.IdempotencyStore.Begin(ctx, s, h, ttl)
}

func (f failingStore) Complete(ctx context.Context, s domain.IdempotencyScope, tok string, r domain.StoredResponse, ttl time.Duration) error {
	if f.complete != nil {
		return f.complete
	}
	return f.IdempotencyStore.Complete(ctx, s, tok, r, ttl)
}

// hangingStore: Begin menunggu sampai ctx selesai (Redis hang).
type hangingStore struct{ domain.IdempotencyStore }

func (hangingStore) Begin(ctx context.Context, _ domain.IdempotencyScope, _ string, _ time.Duration) (string, *domain.IdempotencyRecord, error) {
	<-ctx.Done()
	return "", nil, ctx.Err()
}

func TestIdempotency_StoreFailures(t *testing.T) {
	user := uuid.Must(uuid.NewV7())
	t.Run("Begin gagal → 503 fail closed", func(t *testing.T) {
		h := newIdemHarness(t, failingStore{IdempotencyStore: memory.NewIdempotencyStore(nil), begin: errors.New("redis: connection refused")})
		w := h.send(t, user, uuid.NewString(), amountBody, "")
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || h.calls.Load() != 0 || len(h.errs) != 1 {
			t.Fatalf("status=%d retry-after=%q calls=%d errs=%v; want 503 + Retry-After, tanpa eksekusi, error dicatat",
				w.Code, w.Header().Get("Retry-After"), h.calls.Load(), h.errs)
		}
	})
	// Store menggantung (Redis di-pause): Begin dibatasi beginTimeout, bukan deadline request.
	t.Run("Begin menggantung → 503 cepat, error dicatat", func(t *testing.T) {
		h := newIdemHarness(t, hangingStore{memory.NewIdempotencyStore(nil)})
		start := time.Now()
		w := h.send(t, user, uuid.NewString(), amountBody, "")
		if w.Code != http.StatusServiceUnavailable || h.calls.Load() != 0 || len(h.errs) != 1 {
			t.Fatalf("status=%d calls=%d errs=%v; want 503 tanpa eksekusi, error dicatat", w.Code, h.calls.Load(), h.errs)
		}
		if d := time.Since(start); d > beginTimeout+time.Second {
			t.Errorf("butuh %s; want ≈ beginTimeout %s", d, beginTimeout)
		}
	})
	t.Run("Complete gagal → response tetap terkirim, error dicatat", func(t *testing.T) {
		h := newIdemHarness(t, failingStore{IdempotencyStore: memory.NewIdempotencyStore(nil), complete: errors.New("redis: timeout")})
		w := h.send(t, user, uuid.NewString(), amountBody, "")
		if w.Code != http.StatusCreated || len(h.errs) != 1 || !strings.Contains(h.errs[0], "redis: timeout") {
			t.Fatalf("status=%d errs=%v; want 201 + error tercatat", w.Code, h.errs)
		}
	})
}

func TestIdempotency_MisconfiguredFailsClosed(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	if w := h.send(t, uuid.Nil, uuid.NewString(), amountBody, ""); w.Code != http.StatusInternalServerError || h.calls.Load() != 0 {
		t.Errorf("tanpa principal: status %d calls %d; want 500 tanpa eksekusi", w.Code, h.calls.Load())
	}
	h = newIdemHarness(t, nil)
	if w := h.send(t, uuid.Must(uuid.NewV7()), uuid.NewString(), amountBody, ""); w.Code != http.StatusInternalServerError {
		t.Errorf("tanpa store: status %d; want 500", w.Code)
	}
}

func TestIdempotency_BodyTooLarge(t *testing.T) {
	h := newIdemHarness(t, memory.NewIdempotencyStore(nil))
	big := `{"x":"` + strings.Repeat("a", idempotencyBodyLimit) + `"}`
	if w := h.send(t, uuid.Must(uuid.NewV7()), uuid.NewString(), big, ""); w.Code != http.StatusBadRequest || h.calls.Load() != 0 {
		t.Fatalf("status %d calls %d; want 400 tanpa eksekusi", w.Code, h.calls.Load())
	}
}

func TestRequestHash(t *testing.T) {
	same := []string{`{"a":"1","b":[1,2.50]}`, "{ \"b\" : [1, 2.50],\n\t\"a\":\"1\" }"}
	if requestHash(nil, []byte(same[0])) != requestHash(nil, []byte(same[1])) {
		t.Error("spasi/urutan key mengubah hash")
	}
	for _, diff := range []string{`{"a":"2","b":[1,2.50]}`, `{"a":"1","b":[1,2.5]}`, `{"a":"1","b":[1,2.50],"c":null}`, `{"a":"1"}{"b":2}`} {
		if requestHash(nil, []byte(diff)) == requestHash(nil, []byte(same[0])) {
			t.Errorf("%s: hash sama dengan %s", diff, same[0])
		}
	}
	if requestHash(nil, []byte(`{rusak`)) == requestHash(nil, []byte(`{rusak lain`)) {
		t.Error("body bukan JSON harus di-hash mentah (berbeda)")
	}
}

func TestRequestHash_PathParams(t *testing.T) {
	body := []byte(`{}`)
	a := gin.Params{{Key: "id", Value: "01a1-aaaa"}}
	b := gin.Params{{Key: "id", Value: "01a1-bbbb"}}
	if requestHash(a, body) == requestHash(b, body) {
		t.Error("key sama untuk invoice berbeda menghasilkan hash sama → replay respons invoice lain")
	}
	if requestHash(a, body) == requestHash(nil, body) {
		t.Error("path param tidak ikut hash")
	}
	// Route tanpa param: format lama (SHA-256 body kanonik) — record tersimpan tetap cocok.
	sum := sha256.Sum256([]byte(`{}`))
	if got := requestHash(nil, []byte(`{ }`)); got != hex.EncodeToString(sum[:]) {
		t.Errorf("hash tanpa param berubah format: %s", got)
	}
	// Urutan param tidak berpengaruh; batas key/value tidak bisa digeser lewat isi nilai.
	ab := gin.Params{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}
	ba := gin.Params{{Key: "b", Value: "2"}, {Key: "a", Value: "1"}}
	if requestHash(ab, body) != requestHash(ba, body) {
		t.Error("urutan param mengubah hash")
	}
	// Tanpa pemisah antar param, "a=1b=2" (satu param) == "a=1"+"b=2" (dua param).
	if requestHash(gin.Params{{Key: "a", Value: "1b=2"}}, body) == requestHash(gin.Params{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}, body) {
		t.Error("nilai param bisa meniru param lain")
	}
}
