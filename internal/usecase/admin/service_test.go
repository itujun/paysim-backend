package admin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

func setup(t *testing.T) (*Service, *memory.UserRepository) {
	t.Helper()
	users := memory.NewUserRepository(memory.NewLedger())
	return NewService(Deps{Users: users, Accounts: users}), users
}

func seed(t *testing.T, users *memory.UserRepository, email string, role domain.Role) domain.User {
	t.Helper()
	u := domain.User{Email: email, PasswordHash: "x", Role: role}
	var err error
	switch role {
	case domain.RoleMerchant:
		err = users.CreateWithMerchant(context.Background(), &u, &domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://x"})
	case domain.RoleAdmin:
		err = users.CreateAdmin(context.Background(), &u)
	default:
		err = users.CreateWithWallet(context.Background(), &u)
	}
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func ptr[T any](v T) *T { return &v }

func TestListAccounts(t *testing.T) {
	svc, users := setup(t)
	seed(t, users, "budi@mail.com", domain.RoleUser)
	seed(t, users, "toko@mail.com", domain.RoleMerchant)
	seed(t, users, "ops@mail.com", domain.RoleAdmin)

	res, err := svc.ListAccounts(context.Background(), AccountsInput{Query: "  BUDI "})
	if err != nil || len(res.Items) != 1 || res.Items[0].Email != "budi@mail.com" {
		t.Fatalf("cari email (trim + lowercase) = %+v %v", res.Items, err)
	}
	res, _ = svc.ListAccounts(context.Background(), AccountsInput{Role: "merchant"})
	if len(res.Items) != 1 || res.Items[0].Merchant == nil {
		t.Fatalf("filter role = %+v", res.Items)
	}
	p1, _ := svc.ListAccounts(context.Background(), AccountsInput{Limit: ptr(2)})
	p2, err := svc.ListAccounts(context.Background(), AccountsInput{Limit: ptr(2), Cursor: p1.NextCursor})
	if len(p1.Items) != 2 || p1.NextCursor == "" || err != nil || len(p2.Items) != 1 || p2.NextCursor != "" {
		t.Fatalf("pagination %d/%q + %d/%q %v", len(p1.Items), p1.NextCursor, len(p2.Items), p2.NextCursor, err)
	}
	for name, in := range map[string]AccountsInput{
		"role asing":        {Role: "superadmin"},
		"limit 0":           {Limit: ptr(0)},
		"limit 101":         {Limit: ptr(101)},
		"cursor rusak":      {Cursor: "!!"},
		"q terlalu panjang": {Query: strings.Repeat("a", 255)},
	} {
		if _, err := svc.ListAccounts(context.Background(), in); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSetActive(t *testing.T) {
	svc, users := setup(t)
	u := seed(t, users, "budi@mail.com", domain.RoleUser)
	m := seed(t, users, "toko@mail.com", domain.RoleMerchant)
	a := seed(t, users, "ops@mail.com", domain.RoleAdmin)

	got, err := svc.SetActive(context.Background(), u.ID, false)
	if err != nil || got.IsActive {
		t.Fatalf("nonaktifkan user: %+v %v", got, err)
	}
	// Status ikut ke wallet (mutasi uang menolak akun nonaktif lewat OwnerActive).
	w, _ := users.Ledger().GetByUserID(context.Background(), u.ID)
	if w.OwnerActive {
		t.Error("wallet masih OwnerActive")
	}
	if _, err := svc.SetActive(context.Background(), m.ID, false); err != nil {
		t.Errorf("nonaktifkan merchant: %v", err)
	}
	if mm, _ := users.MerchantOf(m.ID); mm.OwnerActive {
		t.Error("merchant masih OwnerActive")
	}
	if _, err := svc.SetActive(context.Background(), a.ID, false); !errors.Is(err, domain.ErrAdminAccountProtected) {
		t.Errorf("admin: %v", err)
	}
	if acc, _ := users.GetByID(context.Background(), a.ID); !acc.IsActive {
		t.Error("admin ikut dinonaktifkan")
	}
	if _, err := svc.SetActive(context.Background(), uuid.Must(uuid.NewV7()), false); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("tidak ada: %v", err)
	}
}
