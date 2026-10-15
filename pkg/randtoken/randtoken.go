// Package randtoken membuat secret acak ber-entropi tinggi (API key, refresh token)
// beserta hash SHA-256-nya untuk disimpan di database.
//
// SHA-256 tanpa salt sudah cukup di sini (berbeda dengan password) karena secret-nya
// 256-bit acak sehingga tidak bisa ditebak/brute-force, dan hash yang deterministik
// memungkinkan lookup langsung lewat index UNIQUE.
package randtoken

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

const byteLength = 32 // 256-bit entropi

// New menghasilkan prefix + 32 byte acak (base64url tanpa padding, aman di header/URL).
// Prefix (mis. "psk_sb_") memudahkan mengenali jenis secret saat bocor di log/repo.
func New(prefix string) string {
	b := make([]byte, byteLength)
	_, _ = rand.Read(b) // crypto/rand.Read tidak pernah gagal sejak Go 1.24 (crash jika entropy OS rusak)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Hash = SHA-256 hex dari token, untuk disimpan & dicari di database.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
