package accesstoken

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const secret = "0123456789abcdef0123456789abcdef"

var t0 = time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)

func newTestManager() *Manager {
	m := NewManager(secret, "paysim", 15*time.Minute)
	m.now = func() time.Time { return t0 }
	return m
}

func TestIssueVerifyRoundTrip(t *testing.T) {
	m := newTestManager()
	uid := uuid.Must(uuid.NewV7())

	tok, exp, err := m.Issue(uid, "merchant")
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(t0.Add(15 * time.Minute)) {
		t.Errorf("exp = %v", exp)
	}
	c, err := m.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != uid || c.Role != "merchant" || c.ID == "" || !c.ExpiresAt.Equal(exp) {
		t.Errorf("claims = %+v", c)
	}
}

func TestIssue_UniqueJTI(t *testing.T) {
	m := newTestManager()
	uid := uuid.Must(uuid.NewV7())
	a, _, _ := m.Issue(uid, "user")
	b, _, _ := m.Issue(uid, "user")
	ca, _ := m.Verify(a)
	cb, _ := m.Verify(b)
	if ca.ID == cb.ID {
		t.Fatal("jti harus unik per token")
	}
}

func TestVerify_Expiry(t *testing.T) {
	m := newTestManager()
	tok, _, _ := m.Issue(uuid.Must(uuid.NewV7()), "user")

	m.now = func() time.Time { return t0.Add(15*time.Minute + 20*time.Second) } // masih dalam leeway 30s
	if _, err := m.Verify(tok); err != nil {
		t.Fatalf("dalam leeway harus valid: %v", err)
	}
	m.now = func() time.Time { return t0.Add(15*time.Minute + 31*time.Second) }
	if _, err := m.Verify(tok); !errors.Is(err, ErrInvalidToken) || !errors.Is(err, ErrExpired) {
		t.Fatalf("err = %v; want ErrInvalidToken + ErrExpired", err)
	}
}

func TestVerify_Rejects(t *testing.T) {
	m := newTestManager()
	uid := uuid.Must(uuid.NewV7())
	valid, _, _ := m.Issue(uid, "user")

	sign := func(method jwt.SigningMethod, key any, claims jwt.Claims) string {
		s, err := jwt.NewWithClaims(method, claims).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := func() jwtClaims {
		return jwtClaims{Role: "user", RegisteredClaims: jwt.RegisteredClaims{
			Subject: uid.String(), Issuer: "paysim", Audience: jwt.ClaimStrings{audience},
			IssuedAt: jwt.NewNumericDate(t0), ExpiresAt: jwt.NewNumericDate(t0.Add(time.Hour)), ID: "jti-1",
		}}
	}
	with := func(f func(*jwtClaims)) jwtClaims { c := base(); f(&c); return c }

	// Ubah payload (role user → admin) tanpa menandatangani ulang.
	parts := strings.Split(valid, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(payload), `"role":"user"`, `"role":"admin"`, 1))) + "." + parts[2]

	cases := map[string]string{
		"string kosong":  "",
		"bukan JWT":      "abc.def",
		"payload diubah": tampered,
		"secret lain":    sign(jwt.SigningMethodHS256, []byte("secret-lain-yang-juga-32-byte-xx"), base()),
		// Signature diverifikasi sebelum klaim → token palsu yang expired tetap "invalid", bukan "expired".
		"secret lain & expired": sign(jwt.SigningMethodHS256, []byte("secret-lain-yang-juga-32-byte-xx"), with(func(c *jwtClaims) {
			c.IssuedAt, c.ExpiresAt = jwt.NewNumericDate(t0.Add(-2*time.Hour)), jwt.NewNumericDate(t0.Add(-time.Hour))
		})),
		"alg none":          sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, base()),
		"alg HS512":         sign(jwt.SigningMethodHS512, []byte(secret), base()),
		"issuer lain":       sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.Issuer = "evil" })),
		"audience lain":     sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.Audience = jwt.ClaimStrings{"other-api"} })),
		"tanpa exp":         sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.ExpiresAt = nil })),
		"iat di masa depan": sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.IssuedAt = jwt.NewNumericDate(t0.Add(time.Hour)) })),
		"sub bukan uuid":    sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.Subject = "123" })),
		"role kosong":       sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.Role = "" })),
		"tanpa jti":         sign(jwt.SigningMethodHS256, []byte(secret), with(func(c *jwtClaims) { c.ID = "" })),
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := m.Verify(tok)
			if !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("err = %v; want ErrInvalidToken", err)
			}
			// Token palsu/rusak tidak boleh terbaca "expired" — client tidak boleh mencoba refresh.
			if errors.Is(err, ErrExpired) {
				t.Fatalf("token tidak valid tidak boleh ditandai expired: %v", err)
			}
		})
	}
}
