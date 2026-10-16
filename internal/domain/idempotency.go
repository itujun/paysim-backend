package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// IdempotencyScope mengidentifikasi satu Idempotency-Key: pemilik + endpoint + key dari header.
// Pemilik wajib ikut — tanpa itu dua user dengan key sama saling membaca response.
type IdempotencyScope struct {
	UserID   uuid.UUID
	Endpoint string // nama tetap per route, mis. "wallet.transfer" (bukan path mentah)
	Key      string // header Idempotency-Key yang sudah divalidasi
}

// idempotencyNamespace: namespace UUIDv5 milik PaySim. JANGAN diubah — reference_id request
// yang sudah tercatat di ledger tidak akan cocok lagi (backstop retry mati).
var idempotencyNamespace = uuid.MustParse("6f1c2b8e-3d4a-4e5f-9a7b-1c2d3e4f5a6b")

// Reference = UUIDv5(user_id:endpoint:key): reference_id deterministik untuk operasi ini. Retry
// dengan key sama menghasilkan reference yang sama, sehingga usecase bisa mendeteksi operasi
// yang sudah ter-COMMIT walau state Redis hilang (backstop di DB).
func (s IdempotencyScope) Reference() uuid.UUID {
	return uuid.NewSHA1(idempotencyNamespace, []byte(s.UserID.String()+":"+s.Endpoint+":"+s.Key))
}

type IdempotencyStatus string

const (
	IdempotencyProcessing IdempotencyStatus = "processing"
	IdempotencyCompleted  IdempotencyStatus = "completed"
)

// StoredResponse adalah response deterministik yang diputar ulang untuk retry.
type StoredResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

// IdempotencyRecord adalah state key yang SUDAH ada saat Begin dipanggil.
type IdempotencyRecord struct {
	Status      IdempotencyStatus
	RequestHash string
	Response    StoredResponse // hanya terisi bila Completed
}

var (
	// ErrIdempotencyKeyReused: key sama dipakai ulang dengan payload berbeda → 422.
	ErrIdempotencyKeyReused = errors.New("domain: idempotency key dipakai untuk payload berbeda")
	// ErrIdempotencyNotOwner: Complete/Release oleh request yang bukan pemegang key (key sudah
	// kedaluwarsa lalu diambil request lain). State milik request lain tidak diubah.
	ErrIdempotencyNotOwner = errors.New("domain: idempotency key bukan milik request ini")
)

// IdempotencyStore menyimpan state Idempotency-Key (implementasi: Redis). Setiap method atomik.
type IdempotencyStore interface {
	// Begin mengambil key bila belum ada (status processing, TTL ttl) dan mengembalikan token
	// pemilik. Bila key sudah ada: existing terisi, token kosong, tidak ada yang diubah.
	Begin(ctx context.Context, s IdempotencyScope, requestHash string, ttl time.Duration) (token string, existing *IdempotencyRecord, err error)
	// Complete menyimpan response (status completed, TTL ttl) — hanya bila token masih pemilik.
	Complete(ctx context.Context, s IdempotencyScope, token string, res StoredResponse, ttl time.Duration) error
	// Release menghapus key agar klien bisa mengulang — hanya bila token masih pemilik.
	Release(ctx context.Context, s IdempotencyScope, token string) error
}
