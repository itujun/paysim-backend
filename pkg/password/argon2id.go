// Package password melakukan hashing & verifikasi password dengan Argon2id.
// Hash disimpan dalam format PHC agar parameter ikut tersimpan bersama hash:
//
//	$argon2id$v=19$m=19456,t=2,p=1$<salt base64>$<hash base64>
//
// Dengan begitu parameter bisa dinaikkan kelak tanpa merusak hash lama.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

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

type Hasher struct{ p Params }

func NewHasher(p Params) *Hasher { return &Hasher{p: p} }

// Hash membuat hash PHC dengan salt acak baru — password sama menghasilkan hash berbeda.
func (h *Hasher) Hash(plain string) string {
	salt := make([]byte, h.p.SaltLength)
	_, _ = rand.Read(salt) // crypto/rand.Read tidak pernah gagal sejak Go 1.24
	key := argon2.IDKey([]byte(plain), salt, h.p.Iterations, h.p.Memory, h.p.Parallelism, h.p.KeyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, h.p.Memory, h.p.Iterations, h.p.Parallelism,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

// Verify menghitung ulang hash memakai parameter & salt dari encoded,
// lalu membandingkan secara constant-time (tidak membocorkan info lewat waktu).
// Password salah → (false, nil); error hanya untuk hash yang rusak.
func (h *Hasher) Verify(plain, encoded string) (bool, error) {
	p, salt, want, err := decode(encoded)
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(plain), salt, p.Iterations, p.Memory, p.Parallelism, p.KeyLength)
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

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
