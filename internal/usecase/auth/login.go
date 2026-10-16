package auth

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

var (
	// ErrInvalidCredentials sengaja satu error untuk "email tidak ada" & "password salah"
	// agar response tidak membocorkan email mana yang terdaftar.
	ErrInvalidCredentials = errors.New("auth: email atau password salah")
)

type LoginInput struct {
	Email    string
	Password string
}

// Session adalah hasil login/refresh: pasangan access token + refresh token.
type Session struct {
	User             *domain.User
	AccessToken      string
	AccessExpiresAt  time.Time
	RefreshToken     string // plaintext — hanya dikirim ke client via cookie, DB menyimpan hash-nya
	RefreshExpiresAt time.Time
}

// Login memverifikasi kredensial lalu menerbitkan access token (JWT) + refresh token
// yang memulai sesi (family) baru.
func (s *Service) Login(ctx context.Context, in LoginInput) (*Session, error) {
	if in.Email == "" || in.Password == "" {
		return nil, domain.Invalid("credentials", "email dan password wajib diisi")
	}
	// Password > batas register mustahil benar → tolak tanpa Argon2 (cegah hashing input raksasa).
	// Tidak membocorkan apa pun: berlaku sama untuk email terdaftar maupun tidak.
	if utf8.RuneCountInString(in.Password) > maxPasswordLen {
		return nil, ErrInvalidCredentials
	}

	u, err := s.users.GetByEmail(ctx, domain.NormalizeEmail(in.Email))
	switch {
	case errors.Is(err, domain.ErrNotFound):
		// Tetap bayar biaya Argon2 penuh — lihat Service.dummyHash.
		if _, err := s.hasher.Verify(ctx, in.Password, s.dummyHash); err != nil {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	case err != nil:
		return nil, err
	}

	ok, err := s.hasher.Verify(ctx, in.Password, u.PasswordHash)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvalidCredentials
	}
	// Status aktif dicek SETELAH password benar: orang tanpa password tidak bisa
	// mengetahui akun mana yang dinonaktifkan.
	if !u.IsActive {
		return nil, domain.ErrAccountInactive
	}

	// Login = sesi (family) baru dengan umur absolut RefreshTTL sejak sekarang.
	refresh := randtoken.New(refreshTokenPrefix)
	rt := &domain.RefreshToken{
		UserID:    u.ID,
		FamilyID:  uuid.Must(uuid.NewV7()),
		TokenHash: randtoken.Hash(refresh),
		ExpiresAt: s.now().Add(s.cfg.RefreshTTL),
	}
	if err := s.refreshTokens.Create(ctx, rt); err != nil {
		return nil, err
	}
	return s.newSession(u, refresh, rt.ExpiresAt)
}

// newSession menerbitkan access token dan merangkai Session. Dipakai bersama oleh Login
// dan Refresh; penyimpanan refresh token sengaja di luar karena caranya berbeda
// (Login: Create biasa, Refresh: di dalam transaksi Rotate).
func (s *Service) newSession(u *domain.User, refresh string, refreshExp time.Time) (*Session, error) {
	access, accessExp, err := s.tokens.Issue(u.ID, string(u.Role))
	if err != nil {
		return nil, fmt.Errorf("auth: issue access token: %w", err)
	}
	return &Session{
		User:             u,
		AccessToken:      access,
		AccessExpiresAt:  accessExp,
		RefreshToken:     refresh,
		RefreshExpiresAt: refreshExp,
	}, nil
}

// refreshTokenPrefix menandai jenis secret, sama seperti API key ("psk_sb_").
const refreshTokenPrefix = "prt_"
