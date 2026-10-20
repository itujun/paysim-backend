package repotest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/pkg/randtoken"
)

// AccountFixture: repository akun (panel admin) + refresh token dari satu implementasi.
type AccountFixture struct {
	Users         domain.UserRepository
	Accounts      domain.AccountRepository
	RefreshTokens domain.RefreshTokenRepository
}

// RunAccountRepoContract. ListAccounts bersifat global (semua user): setiap subtest memakai
// awalan email unik dan memfilter dengannya, sehingga data test lain tidak ikut terhitung.
func RunAccountRepoContract(t *testing.T, factory func(t *testing.T) AccountFixture) {
	ctx := context.Background()

	seed := func(t *testing.T, f AccountFixture, prefix string) (user, merchant, admin domain.User) {
		t.Helper()
		user = domain.User{Email: prefix + "user@mail.com", PasswordHash: "x", Role: domain.RoleUser}
		if err := f.Users.CreateWithWallet(ctx, &user); err != nil {
			t.Fatal(err)
		}
		merchant = domain.User{Email: prefix + "merchant@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
		m := domain.Merchant{BusinessName: "Toko " + prefix, APIKeyHash: uuid.NewString(), CallbackURL: "https://x.test"}
		if err := f.Users.CreateWithMerchant(ctx, &merchant, &m); err != nil {
			t.Fatal(err)
		}
		admin = domain.User{Email: prefix + "admin@mail.com", PasswordHash: "x"}
		if err := f.Accounts.CreateAdmin(ctx, &admin); err != nil {
			t.Fatal(err)
		}
		return user, merchant, admin
	}

	t.Run("ListAccounts: pasangan 1:1, filter role & email, terbaru dulu, keyset", func(t *testing.T) {
		f := factory(t)
		prefix := "acc-" + strings.ReplaceAll(uuid.NewString()[:8], "-", "") + "-"
		user, merchant, admin := seed(t, f, prefix)
		if admin.Role != domain.RoleAdmin || !admin.IsActive {
			t.Errorf("admin = %+v", admin)
		}

		all, err := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: prefix, Limit: 10})
		if err != nil || len(all) != 3 {
			t.Fatalf("list = %d err %v; want 3", len(all), err)
		}
		if all[0].ID != admin.ID || all[2].ID != user.ID { // dibuat berurutan → terbaru dulu
			t.Errorf("urutan = %s, %s, %s", all[0].Email, all[1].Email, all[2].Email)
		}
		byID := map[uuid.UUID]domain.Account{}
		for _, a := range all {
			byID[a.ID] = a
		}
		if a := byID[user.ID]; a.Wallet == nil || a.Wallet.Balance != 0 || a.Merchant != nil {
			t.Errorf("akun user = %+v", a)
		}
		if a := byID[merchant.ID]; a.Merchant == nil || a.Merchant.BusinessName != "Toko "+prefix || a.Wallet != nil {
			t.Errorf("akun merchant = %+v", a)
		}
		if a := byID[admin.ID]; a.Wallet != nil || a.Merchant != nil {
			t.Errorf("akun admin = %+v", a)
		}

		role := domain.RoleMerchant
		only, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{Role: &role, EmailContains: prefix, Limit: 10})
		if len(only) != 1 || only[0].ID != merchant.ID {
			t.Errorf("filter role merchant = %d akun", len(only))
		}
		page1, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: prefix, Limit: 2})
		last := page1[len(page1)-1]
		page2, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: prefix, Limit: 2, After: &domain.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}})
		if len(page1) != 2 || len(page2) != 1 || page2[0].ID != user.ID {
			t.Errorf("keyset: %d + %d", len(page1), len(page2))
		}
		// Wildcard LIKE di input dicocokkan apa adanya, bukan "semua".
		if got, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: prefix + "%", Limit: 10}); len(got) != 0 {
			t.Errorf("'%%' diperlakukan wildcard: %d akun", len(got))
		}
		if got, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: strings.Replace(prefix, "-", "_", 1), Limit: 10}); len(got) != 0 {
			t.Errorf("'_' diperlakukan wildcard: %d akun", len(got))
		}
	})

	t.Run("SetActive: nonaktif mencabut semua sesi; aktif lagi tidak menghidupkan sesi lama", func(t *testing.T) {
		f := factory(t)
		prefix := "act-" + uuid.NewString()[:8] + "-"
		user, _, _ := seed(t, f, prefix)
		hashes := make([]string, 2)
		for i := range hashes {
			hashes[i] = randtoken.Hash(randtoken.New("rt_"))
			rt := domain.RefreshToken{UserID: user.ID, FamilyID: uuid.New(), TokenHash: hashes[i], ExpiresAt: time.Now().Add(time.Hour)}
			if err := f.RefreshTokens.Create(ctx, &rt); err != nil {
				t.Fatal(err)
			}
		}

		got, err := f.Accounts.SetActive(ctx, user.ID, false)
		if err != nil || got.IsActive || got.ID != user.ID {
			t.Fatalf("nonaktifkan: %+v %v", got, err)
		}
		if _, err := f.Accounts.SetActive(ctx, user.ID, true); err != nil {
			t.Fatal(err)
		}
		for i, h := range hashes {
			if _, err := f.RefreshTokens.Rotate(ctx, h, randtoken.Hash(randtoken.New("rt_")), time.Now()); err == nil {
				t.Errorf("sesi %d masih bisa di-refresh setelah akun pernah dinonaktifkan", i)
			}
		}
		list, _ := f.Accounts.ListAccounts(ctx, domain.AccountFilter{EmailContains: prefix + "user", Limit: 1})
		if len(list) != 1 || !list[0].IsActive {
			t.Errorf("status setelah diaktifkan lagi = %+v", list)
		}
		if _, err := f.Accounts.SetActive(ctx, uuid.Must(uuid.NewV7()), false); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("user asing: %v", err)
		}
	})

	t.Run("CreateAdmin: email duplikat ditolak", func(t *testing.T) {
		f := factory(t)
		email := "dup-" + uuid.NewString()[:8] + "@mail.com"
		a := domain.User{Email: email, PasswordHash: "x"}
		if err := f.Accounts.CreateAdmin(ctx, &a); err != nil {
			t.Fatal(err)
		}
		b := domain.User{Email: email, PasswordHash: "x"}
		if err := f.Accounts.CreateAdmin(ctx, &b); !errors.Is(err, domain.ErrEmailAlreadyExists) {
			t.Fatalf("duplikat: %v", err)
		}
	})
}
