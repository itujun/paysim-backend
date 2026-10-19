// Package secretbox mengenkripsi secret kecil yang harus bisa dibaca kembali (secret webhook
// merchant: HMAC butuh nilai mentah, jadi tidak bisa di-hash seperti API key). AES-256-GCM
// dengan kunci dari env — dump database saja tidak cukup untuk memalsukan webhook.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// KeySize: AES-256.
const KeySize = 32

// version: byte pertama ciphertext. Ruang untuk rotasi kunci/algoritma kelak tanpa migrasi data.
const version byte = 1

var ErrInvalidCiphertext = errors.New("secretbox: ciphertext tidak valid atau kunci salah")

type Box struct {
	aead cipher.AEAD
}

func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secretbox: kunci harus %d byte, dapat %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secretbox: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secretbox: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal: version || nonce acak (12 byte) || ciphertext+tag. Nonce acak per Seal — aman untuk
// jumlah secret yang dienkripsi dengan satu kunci (jauh di bawah batas 2^32 GCM).
func (b *Box) Seal(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secretbox: nonce: %w", err)
	}
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+b.aead.Overhead())
	out = append(append(out, version), nonce...)
	return b.aead.Seal(out, nonce, plaintext, []byte{version}), nil
}

// Open membalik Seal. Ciphertext diubah / kunci berbeda / versi asing → ErrInvalidCiphertext.
func (b *Box) Open(ciphertext []byte) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(ciphertext) < 1+ns+b.aead.Overhead() || ciphertext[0] != version {
		return nil, ErrInvalidCiphertext
	}
	plain, err := b.aead.Open(nil, ciphertext[1:1+ns], ciphertext[1+ns:], []byte{version})
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	return plain, nil
}
