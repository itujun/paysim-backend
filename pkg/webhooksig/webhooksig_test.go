package webhooksig

import (
	"errors"
	"testing"
	"time"
)

var (
	secret = []byte("whsec_test")
	t0     = time.Unix(1_760_000_000, 0)
	body   = []byte(`{"type":"payment.succeeded"}`)
)

// Vektor tetap: merchant di bahasa lain bisa mencocokkan implementasinya dengan nilai ini
// (HMAC-SHA256("whsec_test", "1760000000." + body)).
func TestSign_KnownVector(t *testing.T) {
	// Dihitung independen: python3 hmac.new(b"whsec_test", b"1760000000." + body, sha256).
	const want = "t=1760000000,v1=8f0d197099df96cc553919608b76bbb5b68420f6f29a2794dd930dd99c1ea691"
	if got := Sign(secret, t0, body); got != want {
		t.Fatalf("Sign = %q; want %q", got, want)
	}
}

func TestVerify(t *testing.T) {
	h := Sign(secret, t0, body)
	cases := []struct {
		name   string
		secret []byte
		header string
		body   []byte
		now    time.Time
		want   error
	}{
		{"sah", secret, h, body, t0.Add(4 * time.Minute), nil},
		{"jam merchant sedikit di belakang", secret, h, body, t0.Add(-4 * time.Minute), nil},
		{"secret lain", []byte("whsec_lain"), h, body, t0, ErrMismatch},
		{"body diubah", secret, h, []byte(`{"type":"payment.failed"}`), t0, ErrMismatch},
		{"timestamp diganti", secret, "t=1760000001" + h[len("t=1760000000"):], body, t0, ErrMismatch},
		{"replay di luar toleransi", secret, h, body, t0.Add(6 * time.Minute), ErrExpired},
		{"timestamp jauh di masa depan", secret, h, body, t0.Add(-6 * time.Minute), ErrExpired},
		{"tanpa v1", secret, "t=1760000000", body, t0, ErrMalformed},
		{"tanpa t", secret, h[len("t=1760000000,"):], body, t0, ErrMalformed},
		{"hex rusak", secret, "t=1760000000,v1=zz", body, t0, ErrMalformed},
		{"kosong", secret, "", body, t0, ErrMalformed},
	}
	for _, tc := range cases {
		if err := Verify(tc.secret, tc.header, tc.body, tc.now, DefaultTolerance); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v; want %v", tc.name, err, tc.want)
		}
	}
}
