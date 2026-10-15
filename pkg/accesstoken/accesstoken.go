// Package accesstoken menerbitkan & memverifikasi access token JWT (HS256).
//
// Access token bersifat stateless: server tidak menyimpannya, cukup memverifikasi
// signature + klaim. Karena tidak bisa dicabut, umurnya dibuat pendek (default 15 menit).
package accesstoken

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// audience membatasi token hanya untuk API PaySim (bukan layanan lain yang mungkin
// kebetulan memakai secret/issuer sama).
const audience = "paysim-api"

// leeway mentoleransi selisih jam antar mesin saat mengecek exp/iat.
const leeway = 30 * time.Second

var (
	ErrInvalidToken = errors.New("accesstoken: token tidak valid")
	// ErrExpired selalu dibungkus bersama ErrInvalidToken. Dipisah agar client bisa
	// membedakan "cukup refresh" (expired) dari "harus login ulang" (invalid).
	ErrExpired = errors.New("accesstoken: token kedaluwarsa")
)

// Claims adalah identitas yang dibawa token setelah diverifikasi.
type Claims struct {
	UserID    uuid.UUID
	Role      string
	ID        string // jti — unik per token, berguna untuk denylist/audit kelak
	ExpiresAt time.Time
}

type jwtClaims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type Manager struct {
	secret []byte
	issuer string
	ttl    time.Duration
	now    func() time.Time // diganti di test
}

func NewManager(secret, issuer string, ttl time.Duration) *Manager {
	return &Manager{secret: []byte(secret), issuer: issuer, ttl: ttl, now: time.Now}
}

// Issue menandatangani token baru untuk user; mengembalikan token & waktu kedaluwarsanya.
func (m *Manager) Issue(userID uuid.UUID, role string) (string, time.Time, error) {
	now := m.now()
	exp := now.Add(m.ttl)
	claims := jwtClaims{
		Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			Issuer:    m.issuer,
			Audience:  jwt.ClaimStrings{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.Must(uuid.NewV7()).String(),
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(m.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("accesstoken: sign: %w", err)
	}
	return signed, exp, nil
}

// Verify memeriksa signature dan klaim. Semua kegagalan → ErrInvalidToken (detail ter-wrap),
// supaya pemanggil tidak perlu tahu jenis kegagalannya untuk memutuskan 401.
func (m *Manager) Verify(token string) (Claims, error) {
	var c jwtClaims
	_, err := jwt.ParseWithClaims(token, &c,
		func(*jwt.Token) (any, error) { return m.secret, nil },
		// Pin algoritma: menolak "alg":"none" dan alg confusion (mis. RS256 dengan secret sebagai public key).
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(m.issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(leeway),
		jwt.WithTimeFunc(m.now),
	)
	if errors.Is(err, jwt.ErrTokenExpired) {
		return Claims{}, fmt.Errorf("%w: %w", ErrInvalidToken, ErrExpired)
	}
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}

	userID, err := uuid.Parse(c.Subject)
	if err != nil || c.Role == "" || c.ID == "" {
		return Claims{}, fmt.Errorf("%w: klaim sub/role/jti tidak lengkap", ErrInvalidToken)
	}
	return Claims{UserID: userID, Role: c.Role, ID: c.ID, ExpiresAt: c.ExpiresAt.Time}, nil
}
