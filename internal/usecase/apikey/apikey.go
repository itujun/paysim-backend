// Package apikey membuat API key merchant — satu format untuk register merchant (usecase auth)
// dan rotasi dari dashboard (usecase merchant).
package apikey

import "github.com/itujun/paysim-backend/pkg/randtoken"

// Prefix menandai API key sandbox PaySim — mudah dikenali bila bocor di log/repo.
const Prefix = "psk_sb_"

// New: API key baru (plaintext, ditampilkan sekali) dan hash SHA-256 yang disimpan.
func New() (plain, hash string) {
	plain = randtoken.New(Prefix)
	return plain, randtoken.Hash(plain)
}
