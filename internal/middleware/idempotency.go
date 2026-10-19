package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/handler/http/response"
)

const (
	HeaderIdempotencyKey     = "Idempotency-Key"
	HeaderIdempotentReplayed = "Idempotent-Replayed"

	maxIdempotencyKeyLen = 255
	// idempotencyBodyLimit = batas bindJSON di handler: body dibaca di sini untuk di-hash.
	idempotencyBodyLimit = 64 << 10
	// finishTimeout: menyimpan/melepas key setelah handler selesai memakai ctx terpisah —
	// tetap jalan walau client sudah pergi (499), agar key tidak menggantung sampai TTL.
	finishTimeout = 3 * time.Second
	// beginTimeout: Redis yang menggantung (bukan menolak koneksi) tidak boleh menahan request
	// sampai deadline HTTP_REQUEST_TIMEOUT — gagal cepat 503 + error tercatat.
	beginTimeout = 2 * time.Second

	idempotencyRefKey = "paysim.idempotency_reference"
)

// IdempotencyConfig: store + TTL (config.IdempotencyConfig).
type IdempotencyConfig struct {
	Store         domain.IdempotencyStore
	ProcessingTTL time.Duration
	CompletedTTL  time.Duration
}

// Idempotency mewajibkan header Idempotency-Key dan menjamin request dengan key sama diproses
// paling banyak sekali per pemilik (database-design Bagian 6). Wajib dipasang SETELAH Auth.
//
//   - header kosong/format salah → 400 VALIDATION_ERROR
//   - key sama, payload beda → 422 IDEMPOTENCY_KEY_REUSED
//   - key sama masih diproses → 409 IDEMPOTENCY_IN_PROGRESS
//   - key sama sudah selesai → response tersimpan diputar ulang (Idempotent-Replayed: true)
//   - store tidak terjangkau → 503 (fail closed: mutasi uang tidak berjalan tanpa gerbang)
//
// Hanya hasil deterministik (2xx, 422) yang disimpan; selain itu key dilepas agar klien bisa
// mengulang. Handler membaca reference_id deterministik lewat IdempotencyReference — backstop
// di DB bila state Redis hilang setelah COMMIT.
func Idempotency(cfg IdempotencyConfig, endpoint string) gin.HandlerFunc {
	if endpoint == "" {
		panic("middleware.Idempotency: endpoint wajib diisi")
	}
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok || cfg.Store == nil || cfg.ProcessingTTL <= 0 || cfg.CompletedTTL <= 0 {
			_ = c.Error(errors.New("middleware.Idempotency: dipasang tanpa Auth atau tanpa store/TTL"))
			response.InternalError(c)
			return
		}
		key := c.GetHeader(HeaderIdempotencyKey)
		if !validIdempotencyKey(key) {
			response.Error(c, http.StatusBadRequest, response.CodeValidation,
				"Header Idempotency-Key wajib diisi: 1–255 karakter ASCII tanpa spasi (mis. UUID baru per aksi, dipakai ulang saat retry)")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, idempotencyBodyLimit))
		if err != nil {
			response.Error(c, http.StatusBadRequest, response.CodeBadRequest, "Body request harus JSON valid (maks 64 KiB)")
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))

		scope := domain.IdempotencyScope{UserID: p.UserID, Endpoint: endpoint, Key: key}
		hash := requestHash(c.Params, body)
		beginCtx, cancel := context.WithTimeout(c.Request.Context(), beginTimeout)
		token, existing, err := cfg.Store.Begin(beginCtx, scope, hash, cfg.ProcessingTTL)
		cancel()
		switch {
		case err != nil:
			// ctx request sendiri yang selesai (client pergi / deadline request) → 499/503 biasa;
			// selain itu store yang gagal (termasuk beginTimeout) → 503 + error dicatat.
			if c.Request.Context().Err() != nil && response.ContextError(c, err) {
				return
			}
			_ = c.Error(err)
			c.Header("Retry-After", "1")
			response.Error(c, http.StatusServiceUnavailable, response.CodeUnavailable,
				"Layanan idempotensi tidak tersedia, coba lagi sebentar")
			return
		case existing != nil:
			replay(c, *existing, hash)
			return
		}

		c.Set(idempotencyRefKey, scope.Reference())
		cw := &captureWriter{ResponseWriter: c.Writer}
		c.Writer = cw
		finished := false
		defer func() {
			// Panic di handler (diteruskan ke Recovery): hasil tidak diketahui → lepas key.
			// Bila tx sempat COMMIT, retry ditangkap backstop reference_id di DB.
			if !finished {
				finish(c, cfg, scope, token, nil)
			}
		}()
		c.Next()
		finished = true
		finish(c, cfg, scope, token, cw)
	}
}

// IdempotencyReference: reference_id deterministik dari Idempotency-Key request ini.
// ok=false berarti route tidak melewati middleware Idempotency (bug wiring).
func IdempotencyReference(c *gin.Context) (uuid.UUID, bool) {
	v, ok := c.Get(idempotencyRefKey)
	if !ok {
		return uuid.Nil, false
	}
	ref, ok := v.(uuid.UUID)
	return ref, ok
}

func validIdempotencyKey(k string) bool {
	if len(k) == 0 || len(k) > maxIdempotencyKeyLen {
		return false
	}
	for i := range len(k) {
		if k[i] < 0x21 || k[i] > 0x7e { // ASCII terlihat; tanpa spasi/kontrol/non-ASCII
			return false
		}
	}
	return true
}

// requestHash = SHA-256 body JSON yang dikanonikalisasi (decode → marshal ulang: spasi & urutan
// key tidak berpengaruh, angka dipertahankan apa adanya lewat json.Number). Body yang bukan JSON
// valid di-hash mentah — handler yang akan menolaknya (400, key dilepas).
//
// Path param (mis. :id invoice di POST /payments/:id/pay) ikut di-hash: resource ada di path dan
// body checkout kosong, jadi tanpa ini key yang sama untuk invoice B memutar ulang respons invoice
// A (B tidak terbayar, klien mengira lunas). Route tanpa param = hash body saja — identik dengan
// format sebelumnya, record tersimpan (TTL 24 jam) tetap cocok.
func requestHash(params gin.Params, body []byte) string {
	canon := canonicalBody(body)
	if len(params) > 0 {
		ps := slices.Clone(params)
		slices.SortFunc(ps, func(a, b gin.Param) int { return strings.Compare(a.Key, b.Key) })
		var b bytes.Buffer
		for _, p := range ps { // pemisah NUL: nilai param tidak bisa "menggeser" batas key/value
			b.WriteString(p.Key)
			b.WriteByte('=')
			b.WriteString(p.Value)
			b.WriteByte(0)
		}
		b.WriteByte(0)
		b.Write(canon)
		canon = b.Bytes()
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:])
}

func canonicalBody(body []byte) []byte {
	canon := body
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) == nil && dec.Decode(&struct{}{}) == io.EOF {
		if b, err := json.Marshal(v); err == nil {
			canon = b
		}
	}
	return canon
}

func replay(c *gin.Context, rec domain.IdempotencyRecord, hash string) {
	switch {
	case rec.RequestHash != hash:
		response.Error(c, http.StatusUnprocessableEntity, response.CodeIdempotencyKeyReused,
			"Idempotency-Key sudah dipakai untuk request dengan isi berbeda")
	case rec.Status != domain.IdempotencyCompleted:
		response.Error(c, http.StatusConflict, response.CodeIdempotencyInProgress,
			"Request dengan Idempotency-Key yang sama sedang diproses, coba lagi sebentar")
	default:
		c.Header(HeaderIdempotentReplayed, "true")
		c.Header("Cache-Control", "no-store")
		c.Data(rec.Response.StatusCode, rec.Response.ContentType, rec.Response.Body)
		c.Abort()
	}
}

// deterministic: hasil yang identik bila request diulang. 499/503/500 (sementara) dan 403/404/409
// (state bisa berubah, mis. akun diaktifkan lagi) tidak disimpan.
func deterministic(status int) bool {
	return (status >= 200 && status < 300) || status == http.StatusUnprocessableEntity
}

// finish menyimpan response deterministik atau melepas key. cw nil = handler panic.
func finish(c *gin.Context, cfg IdempotencyConfig, scope domain.IdempotencyScope, token string, cw *captureWriter) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), finishTimeout)
	defer cancel()
	var err error
	if cw != nil && cw.Written() && deterministic(cw.Status()) {
		err = cfg.Store.Complete(ctx, scope, token, domain.StoredResponse{
			StatusCode: cw.Status(), ContentType: cw.Header().Get("Content-Type"), Body: cw.buf.Bytes(),
		}, cfg.CompletedTTL)
	} else {
		err = cfg.Store.Release(ctx, scope, token)
	}
	if err != nil {
		// Response sudah terkirim; cukup dicatat. Key yang gagal dilepas kedaluwarsa sendiri
		// (ProcessingTTL), response yang gagal disimpan tetap aman lewat backstop reference_id.
		_ = c.Error(fmt.Errorf("idempotency %s: %w", scope.Endpoint, err))
	}
}

// captureWriter meneruskan response ke client sambil menyalin body untuk disimpan.
type captureWriter struct {
	gin.ResponseWriter
	buf bytes.Buffer
}

func (w *captureWriter) Write(b []byte) (int, error) {
	w.buf.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *captureWriter) WriteString(s string) (int, error) {
	w.buf.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}
