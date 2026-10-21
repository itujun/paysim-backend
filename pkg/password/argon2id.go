// Package password melakukan hashing & verifikasi password dengan Argon2id.
// Hash disimpan dalam format PHC agar parameter ikut tersimpan bersama hash:
//
//	$argon2id$v=19$m=19456,t=2,p=1$<salt base64>$<hash base64>
//
// Dengan begitu parameter bisa dinaikkan kelak tanpa merusak hash lama.
package password

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Params mengatur biaya Argon2id. Memory dalam KiB.
type Params struct {
	Memory      uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultParams = rekomendasi minimum OWASP (m=19 MiB, t=2, p=1): cukup kuat,
// tetap ringan untuk VPS kecil (~19 MiB RAM per hashing yang berjalan bersamaan).
var DefaultParams = Params{Memory: 19 * 1024, Iterations: 2, Parallelism: 1, SaltLength: 16, KeyLength: 32}

// Batas atas saat mem-parsing hash, agar hash rusak/jahat tidak memicu alokasi raksasa.
const (
	maxMemory     = 1024 * 1024 // 1 GiB
	maxIterations = 64
	maxKeyLength  = 1024
)

var ErrMalformedHash = errors.New("password: format hash tidak valid")

var b64 = base64.RawStdEncoding

// Hasher membatasi jumlah hashing yang berjalan bersamaan dengan semaphore.
// Tanpa batas, N request serentak memakan N × Params.Memory RAM (200 × 19 MiB ≈ 4 GB) —
// vektor DoS memori. Dengan batas, request ke-(kapasitas+1) mengantre sampai slot
// kosong atau ctx-nya selesai.
type Hasher struct {
	p      Params
	sem    chan struct{}
	idKey  func(password, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte // diganti di test
	onWait func(time.Duration)
}

// Option mengatur Hasher opsional (mis. observer metrik) tanpa mengubah tanda tangan NewHasher.
type Option func(*Hasher)

// WithWaitObserver: fn menerima lama menunggu slot semaphore setiap Hash/Verify — termasuk yang
// berakhir karena ctx selesai (antrean tetap terjadi). Dipakai metrik (observability), bukan
// logika; package ini tidak bergantung pada library metrik.
func WithWaitObserver(fn func(time.Duration)) Option { return func(h *Hasher) { h.onWait = fn } }

// NewHasher: maxConcurrent ≤ 0 → runtime.GOMAXPROCS(0). Argon2id (p=1) memakai satu core
// penuh per hashing, jadi melebihi jumlah CPU hanya menambah antrean di scheduler sekaligus RAM.
// GOMAXPROCS (bukan NumCPU) karena sejak Go 1.25 ia mengikuti limit CPU cgroup container,
// sedangkan NumCPU selalu melaporkan CPU mesin host.
func NewHasher(p Params, maxConcurrent int, opts ...Option) *Hasher {
	if maxConcurrent <= 0 {
		maxConcurrent = runtime.GOMAXPROCS(0)
	}
	h := &Hasher{p: p, sem: make(chan struct{}, maxConcurrent), idKey: argon2.IDKey}
	for _, o := range opts {
		o(h)
	}
	return h
}

// InUse: slot yang sedang menghitung hash. Capacity: jumlah slot. Dibaca metrik saat scrape.
func (h *Hasher) InUse() int    { return len(h.sem) }
func (h *Hasher) Capacity() int { return cap(h.sem) }

// Hash membuat hash PHC dengan salt acak baru — password sama menghasilkan hash berbeda.
// Mengembalikan ctx.Err() jika ctx selesai saat masih mengantre.
func (h *Hasher) Hash(ctx context.Context, plain string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()

	salt := make([]byte, h.p.SaltLength)
	_, _ = rand.Read(salt) // crypto/rand.Read tidak pernah gagal sejak Go 1.24
	key := h.idKey([]byte(plain), salt, h.p.Iterations, h.p.Memory, h.p.Parallelism, h.p.KeyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, h.p.Memory, h.p.Iterations, h.p.Parallelism,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// Verify menghitung ulang hash memakai parameter & salt dari encoded,
// lalu membandingkan secara constant-time (tidak membocorkan info lewat waktu).
// Password salah → (false, nil); error hanya untuk hash yang rusak.
// Verify memakai semaphore yang sama dengan Hash (biayanya identik).
func (h *Hasher) Verify(ctx context.Context, plain, encoded string) (bool, error) {
	p, salt, want, err := decode(encoded) // murah — dilakukan sebelum mengantre
	if err != nil {
		return false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	defer h.release()

	got := h.idKey([]byte(plain), salt, p.Iterations, p.Memory, p.Parallelism, p.KeyLength)
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

func (h *Hasher) acquire(ctx context.Context) error {
	// Cek ctx dulu: select memilih acak bila keduanya siap, padahal ctx yang sudah
	// selesai harus selalu menang (request sudah ditinggal client).
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.onWait != nil {
		defer func(start time.Time) { h.onWait(time.Since(start)) }(time.Now())
	}
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() { <-h.sem }

func decode(encoded string) (Params, []byte, []byte, error) {
	// "" | "argon2id" | "v=19" | "m=..,t=..,p=.." | salt | hash
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Params{}, nil, nil, ErrMalformedHash
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Params{}, nil, nil, ErrMalformedHash
	}

	var p Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Iterations, &p.Parallelism); err != nil ||
		p.Memory == 0 || p.Memory > maxMemory || p.Iterations == 0 || p.Iterations > maxIterations || p.Parallelism == 0 {
		return Params{}, nil, nil, ErrMalformedHash
	}

	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return Params{}, nil, nil, ErrMalformedHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) == 0 || len(key) > maxKeyLength {
		return Params{}, nil, nil, ErrMalformedHash
	}
	p.KeyLength = uint32(len(key)) //nolint:gosec // G115 aman: len(key) sudah dibatasi maxKeyLength
	return p, salt, key, nil
}
