package secretbox

import (
	"bytes"
	"errors"
	"testing"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, KeySize) }

func TestSealOpen(t *testing.T) {
	box, err := New(key(1))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("whsec_rahasia")
	a, _ := box.Seal(plain)
	b, _ := box.Seal(plain)
	if bytes.Equal(a, b) {
		t.Error("dua Seal identik — nonce tidak acak")
	}
	if bytes.Contains(a, plain) {
		t.Error("plaintext terlihat di ciphertext")
	}
	got, err := box.Open(a)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestOpenRejects(t *testing.T) {
	box, _ := New(key(1))
	other, _ := New(key(2))
	ct, _ := box.Seal([]byte("whsec_x"))
	flipped := bytes.Clone(ct)
	flipped[len(flipped)-1] ^= 1
	badVersion := bytes.Clone(ct)
	badVersion[0] = 2
	cases := map[string]struct {
		box *Box
		ct  []byte
	}{
		"kunci lain":     {other, ct},
		"bit diubah":     {box, flipped},
		"versi asing":    {box, badVersion},
		"terlalu pendek": {box, ct[:10]},
		"kosong":         {box, nil},
	}
	for name, tc := range cases {
		if _, err := tc.box.Open(tc.ct); !errors.Is(err, ErrInvalidCiphertext) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestNewKeySize(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("kunci %d byte diterima", n)
		}
	}
}
