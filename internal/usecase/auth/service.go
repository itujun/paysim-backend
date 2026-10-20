// Package auth berisi logika bisnis autentikasi: register, login, refresh, logout.
package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// PasswordHasher adalah port ke algoritma hashing (implementasi: pkg/password, Argon2id).
// Didefinisikan di sini — sisi pemakai — agar test bisa memakai fake yang cepat.
// Menerima ctx karena hashing dibatasi semaphore: request yang ditinggal client
// atau melewati deadline berhenti mengantre dan mengembalikan ctx.Err().
type PasswordHasher interface {
	Hash(ctx context.Context, plain string) (string, error)
	Verify(ctx context.Context, plain, encoded string) (bool, error)
}

// TokenIssuer menerbitkan access token (implementasi: pkg/accesstoken, JWT HS256).
type TokenIssuer interface {
	Issue(userID uuid.UUID, role string) (token string, expiresAt time.Time, err error)
}

type Deps struct {
	Users         domain.UserRepository
	RefreshTokens domain.RefreshTokenRepository
	Hasher        PasswordHasher
	Tokens        TokenIssuer
	// Secrets mengenkripsi secret webhook merchant saat register (pkg/secretbox).
	Secrets domain.SecretCipher
	// Admins: pembuatan akun admin (hanya CLI cmd/admin — tidak ada endpoint publik).
	Admins domain.AccountRepository
}

type Config struct {
	// RequireHTTPSCallback menolak callback URL http:// (aktif di production).
	RequireHTTPSCallback bool
	RefreshTTL           time.Duration
}

type Service struct {
	users         domain.UserRepository
	refreshTokens domain.RefreshTokenRepository
	hasher        PasswordHasher
	tokens        TokenIssuer
	secrets       domain.SecretCipher
	admins        domain.AccountRepository
	cfg           Config
	now           func() time.Time // diganti di test

	// dummyHash dipakai saat email tidak terdaftar: Verify tetap dijalankan agar waktu respons
	// sama dengan kasus password salah, sehingga keberadaan email tidak bisa ditebak lewat timing.
	// Dibuat saat startup dengan hasher yang sama → biaya komputasinya identik dengan hash asli.
	dummyHash string
}

func NewService(d Deps, cfg Config) (*Service, error) {
	dummy, err := d.Hasher.Hash(context.Background(), "paysim-dummy-password")
	if err != nil {
		return nil, fmt.Errorf("auth: buat dummy hash: %w", err)
	}
	return &Service{
		users:         d.Users,
		refreshTokens: d.RefreshTokens,
		hasher:        d.Hasher,
		tokens:        d.Tokens,
		secrets:       d.Secrets,
		admins:        d.Admins,
		cfg:           cfg,
		now:           time.Now,
		dummyHash:     dummy,
	}, nil
}
