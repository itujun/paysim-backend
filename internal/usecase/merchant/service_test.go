package merchant

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/internal/usecase/apikey"
	"github.com/itujun/paysim-backend/pkg/randtoken"
	"github.com/itujun/paysim-backend/pkg/secretbox"
)

func setup(t *testing.T) (*Service, *memory.Ledger, *secretbox.Box, domain.Merchant) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{3}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	l := memory.NewLedger()
	u := domain.User{Email: uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	old, _ := box.Seal([]byte("whsec_lama"))
	m := domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://x.test", WebhookSecretEnc: old}
	if err := memory.NewUserRepository(l).CreateWithMerchant(context.Background(), &u, &m); err != nil {
		t.Fatal(err)
	}
	return NewService(Deps{Merchants: l.Merchants(), Settings: l.Merchants(), Secrets: box}, Config{RequireHTTPSCallback: true}), l, box, m
}

func storedSecret(t *testing.T, l *memory.Ledger, box *secretbox.Box, m domain.Merchant) string {
	t.Helper()
	got, err := l.Merchants().GetByID(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := box.Open(got.WebhookSecretEnc)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

func TestRotateSecret(t *testing.T) {
	svc, l, box, m := setup(t)
	a, err := svc.RotateSecret(context.Background(), m.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a, domain.WebhookSecretPrefix) || a == "whsec_lama" {
		t.Errorf("secret baru = %q", a)
	}
	if got := storedSecret(t, l, box, m); got != a {
		t.Errorf("tersimpan %q; want %q (secret lama tidak berlaku lagi)", got, a)
	}
	b, _ := svc.RotateSecret(context.Background(), m.UserID)
	if b == a || storedSecret(t, l, box, m) != b {
		t.Error("rotasi kedua tidak menghasilkan secret baru")
	}
}

func TestRotateSecret_Rejections(t *testing.T) {
	svc, l, box, m := setup(t)
	if _, err := svc.RotateSecret(context.Background(), uuid.Must(uuid.NewV7())); !errors.Is(err, ErrMerchantMissing) || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("merchant hilang: %v", err)
	}
	l.SetOwnerActive(m.UserID, false)
	if _, err := svc.RotateSecret(context.Background(), m.UserID); !errors.Is(err, domain.ErrAccountInactive) {
		t.Errorf("nonaktif: %v", err)
	}
	if got := storedSecret(t, l, box, m); got != "whsec_lama" {
		t.Errorf("penolakan mengubah secret: %q", got)
	}
	l.SetOwnerActive(m.UserID, true)
	svc.secrets = nil
	if _, err := svc.RotateSecret(context.Background(), m.UserID); err == nil {
		t.Error("tanpa cipher: err = nil")
	}
}

func TestRotateAPIKey(t *testing.T) {
	svc, l, _, m := setup(t)
	key, err := svc.RotateAPIKey(context.Background(), m.UserID)
	if err != nil || !strings.HasPrefix(key, apikey.Prefix) {
		t.Fatalf("key %q err %v", key, err)
	}
	if got, err := l.Merchants().GetByAPIKeyHash(context.Background(), randtoken.Hash(key)); err != nil || got.ID != m.ID {
		t.Fatalf("key baru tidak terpasang: %v", err)
	}
	if _, err := l.Merchants().GetByAPIKeyHash(context.Background(), m.APIKeyHash); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("hash lama masih berlaku: %v", err)
	}
	l.SetOwnerActive(m.UserID, false)
	if _, err := svc.RotateAPIKey(context.Background(), m.UserID); !errors.Is(err, domain.ErrAccountInactive) {
		t.Errorf("nonaktif: %v", err)
	}
	if got, _ := l.Merchants().GetByID(context.Background(), m.ID); got.APIKeyHash != randtoken.Hash(key) {
		t.Error("penolakan mengubah key")
	}
}

func TestUpdateCallbackURL(t *testing.T) {
	svc, l, _, m := setup(t)
	got, err := svc.UpdateCallbackURL(context.Background(), m.UserID, "  https://baru.test/hook ")
	if err != nil || got != "https://baru.test/hook" {
		t.Fatalf("%q %v", got, err)
	}
	if mm, _ := l.Merchants().GetByID(context.Background(), m.ID); mm.CallbackURL != "https://baru.test/hook" {
		t.Errorf("tersimpan %q", mm.CallbackURL)
	}
	var ve *domain.ValidationError
	if _, err := svc.UpdateCallbackURL(context.Background(), m.UserID, "  "); !errors.As(err, &ve) || ve.Message != "wajib diisi" {
		t.Errorf("kosong: %v; want pesan \"wajib diisi\"", err)
	}
	for _, raw := range []string{"", "   ", "http://baru.test", "ftp://x.test", "https://u:p@x.test", "/relatif"} {
		if _, err := svc.UpdateCallbackURL(context.Background(), m.UserID, raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	l.SetOwnerActive(m.UserID, false)
	if _, err := svc.UpdateCallbackURL(context.Background(), m.UserID, "https://lain.test"); !errors.Is(err, domain.ErrAccountInactive) {
		t.Errorf("nonaktif: %v", err)
	}
	if mm, _ := l.Merchants().GetByID(context.Background(), m.ID); mm.CallbackURL != "https://baru.test/hook" {
		t.Errorf("penolakan mengubah callback: %q", mm.CallbackURL)
	}
	if _, err := svc.UpdateCallbackURL(context.Background(), uuid.Must(uuid.NewV7()), "https://x.test"); !errors.Is(err, ErrMerchantMissing) {
		t.Errorf("merchant hilang: %v", err)
	}
}
