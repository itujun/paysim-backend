package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// RefreshToken adalah token opaque sekali pakai untuk menerbitkan access token baru.
// Setiap rotasi menghasilkan token baru dengan FamilyID yang sama (satu family = satu sesi login).
// Jika token yang sudah di-revoke dipakai lagi (reuse), seluruh family di-revoke.
type RefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	FamilyID  uuid.UUID
	TokenHash string // SHA-256 hex, bukan plaintext
	ExpiresAt time.Time
	Revoked   bool
	CreatedAt time.Time
}

var (
	// ErrRefreshTokenReused: token yang sudah di-revoke dipakai lagi. Tanda token dicuri
	// (salah satu dari pencuri/pemilik sudah memakainya) → seluruh family dicabut.
	ErrRefreshTokenReused  = errors.New("domain: refresh token sudah pernah dipakai")
	ErrRefreshTokenExpired = errors.New("domain: refresh token kedaluwarsa")
	ErrAccountInactive     = errors.New("domain: akun dinonaktifkan")
)

func (t RefreshToken) IsExpired(now time.Time) bool { return !now.Before(t.ExpiresAt) }

// CheckUsable memutuskan apakah token boleh dirotasi. Urutan disengaja:
//  1. reuse   — dicek pertama, supaya token curian yang kebetulan sudah expired tetap memicu alarm.
//  2. expired
//  3. pemilik nonaktif — akun dinonaktifkan setelah login tidak boleh memperpanjang sesi.
func (t RefreshToken) CheckUsable(now time.Time, owner User) error {
	switch {
	case t.Revoked:
		return ErrRefreshTokenReused
	case t.IsExpired(now):
		return ErrRefreshTokenExpired
	case !owner.IsActive:
		return ErrAccountInactive
	}
	return nil
}

// RevokesSession: kegagalan mana yang mewajibkan seluruh family dicabut (dan pencabutan itu
// di-commit walau rotasi gagal). Expired tidak — token itu sudah mati dengan sendirinya.
func RevokesSession(err error) bool {
	return errors.Is(err, ErrRefreshTokenReused) || errors.Is(err, ErrAccountInactive)
}

// RefreshRotation adalah hasil rotasi sukses. Owner diambil di dalam transaksi yang sama,
// sehingga setelah COMMIT tidak ada lagi akses DB yang bisa gagal.
type RefreshRotation struct {
	Old   RefreshToken
	Next  RefreshToken
	Owner User
}

// Successor membuat token pengganti hasil rotasi: user & family sama, dan ExpiresAt
// DIWARISI (bukan diperpanjang) — sesi punya umur absolut sejak login, sehingga sesi
// (termasuk yang dicuri) tidak bisa hidup selamanya hanya karena terus di-refresh.
func (t RefreshToken) Successor(tokenHash string) RefreshToken {
	return RefreshToken{UserID: t.UserID, FamilyID: t.FamilyID, TokenHash: tokenHash, ExpiresAt: t.ExpiresAt}
}

// RefreshTokenRepository menyimpan refresh token (hanya hash-nya).
type RefreshTokenRepository interface {
	// Create menyimpan token baru; mengisi ID & CreatedAt pada t.
	Create(ctx context.Context, t *RefreshToken) error

	// Rotate mengganti token ber-hash oldHash dengan Successor(nextHash) dalam SATU transaksi:
	// token lama + pemiliknya dibaca dengan lock pada baris token, lalu CheckUsable(now, owner).
	//   - tidak ada                    → ErrNotFound
	//   - RevokesSession(err) (reuse/nonaktif) → family di-revoke & DI-COMMIT, lalu err
	//   - expired                      → ErrRefreshTokenExpired, tidak ada perubahan
	//   - valid                        → lama di-revoke, pengganti disimpan
	// Lock menjamin dua refresh serentak dengan token sama tidak bisa sama-sama berhasil.
	Rotate(ctx context.Context, oldHash, nextHash string, now time.Time) (RefreshRotation, error)

	// RevokeFamily mencabut semua token dalam satu sesi.
	RevokeFamily(ctx context.Context, familyID uuid.UUID) error

	// RevokeFamilyByTokenHash mencabut sesi tempat token itu berada (logout).
	// Token tak dikenal / sudah dicabut bukan error — logout bersifat idempoten.
	RevokeFamilyByTokenHash(ctx context.Context, tokenHash string) error

	// RevokeAllForUser mencabut semua sesi milik user (logout dari semua perangkat).
	RevokeAllForUser(ctx context.Context, userID uuid.UUID) error
}
