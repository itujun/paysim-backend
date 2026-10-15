package password

import (
	"errors"
	"strings"
	"testing"
)

// Parameter ringan khusus test agar suite tetap cepat; format & logika identik.
var fast = NewHasher(Params{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32})

func TestHashVerifyRoundTrip(t *testing.T) {
	h := fast.Hash("Rahasia123")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("format PHC tidak sesuai: %s", h)
	}
	if ok, err := fast.Verify("Rahasia123", h); err != nil || !ok {
		t.Fatalf("password benar ditolak: ok=%v err=%v", ok, err)
	}
	if ok, err := fast.Verify("rahasia123", h); err != nil || ok {
		t.Fatalf("password salah diterima: ok=%v err=%v", ok, err)
	}
}

func TestHashUsesRandomSalt(t *testing.T) {
	a, b := fast.Hash("sama"), fast.Hash("sama")
	if a == b {
		t.Fatal("dua hash password yang sama harus berbeda (salt acak)")
	}
}

// Verify wajib memakai parameter dari hash, bukan dari Hasher — supaya hash lama
// tetap valid saat DefaultParams dinaikkan.
func TestVerifyUsesParamsFromHash(t *testing.T) {
	h := fast.Hash("pw")
	other := NewHasher(DefaultParams)
	if ok, err := other.Verify("pw", h); err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestDefaultParams(t *testing.T) {
	if h := NewHasher(DefaultParams).Hash("pw"); !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("h=%s", h)
	}
}

func TestVerifyMalformed(t *testing.T) {
	valid := fast.Hash("pw")
	parts := strings.Split(valid, "$")
	salt, key := parts[4], parts[5]

	cases := map[string]string{
		"kosong":          "",
		"bcrypt":          "$2a$10$abcdefghijklmnopqrstuv",
		"argon2i":         "$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key,
		"versi lain":      "$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key,
		"param rusak":     "$argon2id$v=19$m=x,t=1,p=1$" + salt + "$" + key,
		"memory nol":      "$argon2id$v=19$m=0,t=1,p=1$" + salt + "$" + key,
		"memory raksasa":  "$argon2id$v=19$m=99999999,t=1,p=1$" + salt + "$" + key,
		"iterasi raksasa": "$argon2id$v=19$m=64,t=1000,p=1$" + salt + "$" + key,
		"salt bukan b64":  "$argon2id$v=19$m=64,t=1,p=1$!!!$" + key,
		"hash kosong":     "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$",
		"bagian kurang":   "$argon2id$v=19$m=64,t=1,p=1$" + salt,
	}
	for name, enc := range cases {
		t.Run(name, func(t *testing.T) {
			if ok, err := fast.Verify("pw", enc); !errors.Is(err, ErrMalformedHash) || ok {
				t.Fatalf("ok=%v err=%v; want ErrMalformedHash", ok, err)
			}
		})
	}
}
