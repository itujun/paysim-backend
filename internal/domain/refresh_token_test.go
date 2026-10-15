package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRefreshToken_CheckUsable(t *testing.T) {
	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	active, inactive := User{IsActive: true}, User{IsActive: false}
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	cases := []struct {
		name  string
		tok   RefreshToken
		owner User
		want  error
	}{
		{"valid", RefreshToken{ExpiresAt: now.Add(time.Second)}, active, nil},
		{"expired tepat di batas", RefreshToken{ExpiresAt: now}, active, ErrRefreshTokenExpired},
		{"revoked", RefreshToken{Revoked: true, ExpiresAt: future}, active, ErrRefreshTokenReused},
		{"pemilik nonaktif", RefreshToken{ExpiresAt: future}, inactive, ErrAccountInactive},
		// Urutan: reuse → expired → nonaktif.
		{"revoked & expired → reuse", RefreshToken{Revoked: true, ExpiresAt: past}, active, ErrRefreshTokenReused},
		{"revoked & nonaktif → reuse", RefreshToken{Revoked: true, ExpiresAt: future}, inactive, ErrRefreshTokenReused},
		{"expired & nonaktif → expired", RefreshToken{ExpiresAt: past}, inactive, ErrRefreshTokenExpired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.tok.CheckUsable(now, tc.owner); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestRevokesSession(t *testing.T) {
	for err, want := range map[error]bool{
		ErrRefreshTokenReused:  true,
		ErrAccountInactive:     true,
		ErrRefreshTokenExpired: false,
		ErrNotFound:            false,
	} {
		if got := RevokesSession(err); got != want {
			t.Errorf("RevokesSession(%v) = %v; want %v", err, got, want)
		}
	}
}

func TestRefreshToken_Successor(t *testing.T) {
	old := RefreshToken{
		ID: uuid.Must(uuid.NewV7()), UserID: uuid.Must(uuid.NewV7()), FamilyID: uuid.Must(uuid.NewV7()),
		TokenHash: "lama", ExpiresAt: time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC), Revoked: true,
	}
	next := old.Successor("baru")
	if next.UserID != old.UserID || next.FamilyID != old.FamilyID || !next.ExpiresAt.Equal(old.ExpiresAt) {
		t.Errorf("harus mewarisi user, family & expiry: %+v", next)
	}
	if next.TokenHash != "baru" || next.Revoked || next.ID != uuid.Nil {
		t.Errorf("token baru harus bersih: %+v", next)
	}
}
