// Package keyset: cursor opaque untuk pagination keyset (created_at, id) terbaru dulu — dipakai
// riwayat wallet & daftar invoice merchant. Satu format, satu aturan decode ketat.
package keyset

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// payload: isi cursor sebelum base64url. Opaque bagi klien — bentuknya boleh berubah.
type payload struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

func Encode(c domain.Cursor) string {
	b, _ := json.Marshal(payload{At: c.CreatedAt.UTC(), ID: c.ID}) // tipe tetap, tidak bisa gagal
	return base64.RawURLEncoding.EncodeToString(b)
}

// Decode menolak (domain.Invalid "cursor") base64 rusak, field asing, sisa data, dan nilai nol.
func Decode(s string) (domain.Cursor, error) {
	invalid := domain.Invalid("cursor", "tidak valid")
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return domain.Cursor{}, invalid
	}
	var p payload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.More() || p.At.IsZero() || p.ID == uuid.Nil {
		return domain.Cursor{}, invalid
	}
	return domain.Cursor{CreatedAt: p.At, ID: p.ID}, nil
}

// Page memotong hasil yang diambil dengan limit+1 baris: baris ekstra = masih ada halaman
// berikutnya (tanpa COUNT(*)). key mengambil (created_at, id) item terakhir halaman ini.
func Page[T any](rows []T, limit int, key func(T) domain.Cursor) ([]T, string) {
	if len(rows) <= limit {
		return rows, ""
	}
	page := rows[:limit]
	return page, Encode(key(page[limit-1]))
}
