package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// fakeMerchants: satu merchant ber-key validKey; err (bila diisi) dikembalikan untuk semua lookup.
type fakeMerchants struct {
	m     domain.Merchant
	err   error
	calls int
}

func (f *fakeMerchants) GetByUserID(context.Context, uuid.UUID) (domain.Merchant, error) {
	panic("tidak dipakai APIKeyAuth")
}

func (f *fakeMerchants) GetByID(context.Context, uuid.UUID) (domain.Merchant, error) {
	panic("tidak dipakai APIKeyAuth")
}

func (f *fakeMerchants) GetByAPIKeyHash(_ context.Context, hash string) (domain.Merchant, error) {
	f.calls++
	if f.err != nil {
		return domain.Merchant{}, f.err
	}
	if hash != f.m.APIKeyHash {
		return domain.Merchant{}, domain.ErrNotFound
	}
	return f.m, nil
}

const validKey = "psk_sb_valid-key"

func newAPIKeyRouter(f *fakeMerchants) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/pay", APIKeyAuth(f), RequireRole(domain.RoleMerchant), func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		c.JSON(http.StatusOK, gin.H{"ok": ok, "user_id": p.UserID, "role": p.Role})
	})
	return r
}

func TestAPIKeyAuth_Valid(t *testing.T) {
	f := &fakeMerchants{m: domain.Merchant{ID: uuid.Must(uuid.NewV7()), UserID: uuid.Must(uuid.NewV7()), APIKeyHash: randtoken.Hash(validKey)}}
	// Skema case-insensitive (RFC 7235), sama dengan Auth.
	w := get(newAPIKeyRouter(f), "/pay", "bearer "+validKey)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var body struct {
		UserID uuid.UUID   `json:"user_id"`
		Role   domain.Role `json:"role"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	// Principal = USER pemilik merchant (bukan merchant ID): rate limit ByUser & Idempotency
	// berbagi jatah/scope dengan jalur JWT dashboard.
	if body.UserID != f.m.UserID || body.Role != domain.RoleMerchant {
		t.Errorf("principal = %+v; want user %s role merchant", body, f.m.UserID)
	}
}

func TestAPIKeyAuth_Rejected(t *testing.T) {
	cases := []struct {
		name      string
		authz     string
		wantQuery bool
	}{
		{"tanpa header", "", false},
		{"skema Basic", "Basic " + validKey, false},
		{"bearer kosong", "Bearer ", false},
		{"tanpa prefix (mis. JWT salah alamat)", "Bearer eyJhbGciOiJIUzI1NiJ9.x.y", false},
		{"key tidak dikenal", "Bearer psk_sb_asing", true},
		{"key benar + spasi", "Bearer " + validKey + " x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeMerchants{m: domain.Merchant{UserID: uuid.Must(uuid.NewV7()), APIKeyHash: randtoken.Hash(validKey)}}
			w := get(newAPIKeyRouter(f), "/pay", tc.authz)
			if w.Code != http.StatusUnauthorized || errCode(w) != "UNAUTHORIZED" {
				t.Fatalf("status %d code %s; want 401 UNAUTHORIZED", w.Code, errCode(w))
			}
			if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), `Bearer realm="paysim-api"`) {
				t.Errorf("WWW-Authenticate = %q", w.Header().Get("WWW-Authenticate"))
			}
			if (f.calls > 0) != tc.wantQuery {
				t.Errorf("lookup DB = %d; want query=%v", f.calls, tc.wantQuery)
			}
		})
	}
}

func TestAPIKeyAuth_StoreErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{errors.New("db mati"), http.StatusInternalServerError},
		{context.DeadlineExceeded, http.StatusServiceUnavailable},
		{context.Canceled, 499},
	}
	for _, tc := range cases {
		f := &fakeMerchants{err: tc.err}
		if w := get(newAPIKeyRouter(f), "/pay", "Bearer "+validKey); w.Code != tc.status {
			t.Errorf("%v: status %d; want %d", tc.err, w.Code, tc.status)
		}
	}
}
