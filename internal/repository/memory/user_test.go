package memory_test

import (
	"context"
	"errors"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

// Wallet hasil register harus wallet NYATA di Ledger: terbaca GetByUserID dan bisa dimutasi
// lewat WithinTx — bukan sekadar penanda bahwa user "punya wallet".
func TestUserRepository_CreateWithWalletUsesSharedLedger(t *testing.T) {
	ctx := context.Background()
	ledger := memory.NewLedger()
	users := memory.NewUserRepository(ledger)

	u := domain.User{Email: "budi@mail.com", PasswordHash: "x", Role: domain.RoleUser}
	if err := users.CreateWithWallet(ctx, &u); err != nil {
		t.Fatal(err)
	}
	w, err := ledger.GetByUserID(ctx, u.ID)
	if err != nil {
		t.Fatalf("wallet tidak ada di Ledger: %v", err)
	}
	if w.Balance != 0 {
		t.Errorf("saldo awal = %s, want 0.00", w.Balance)
	}

	err = ledger.WithinTx(ctx, func(ctx context.Context, r domain.Repos) error {
		locked, err := r.Wallets.LockByIDs(ctx, w.ID)
		if err != nil {
			return err
		}
		if err := locked[0].Credit(5_000_00); err != nil {
			return err
		}
		return r.Wallets.UpdateBalance(ctx, w.ID, locked[0].Balance)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ledger.GetByUserID(ctx, u.ID); got.Balance != 5_000_00 {
		t.Errorf("saldo setelah credit = %s, want 5000.00", got.Balance)
	}
}

func TestUserRepository_DuplicateEmailCreatesNoWallet(t *testing.T) {
	ctx := context.Background()
	ledger := memory.NewLedger()
	users := memory.NewUserRepository(ledger)

	first := domain.User{Email: "budi@mail.com", PasswordHash: "x", Role: domain.RoleUser}
	if err := users.CreateWithWallet(ctx, &first); err != nil {
		t.Fatal(err)
	}
	dup := domain.User{Email: "budi@mail.com", PasswordHash: "y", Role: domain.RoleUser}
	if err := users.CreateWithWallet(ctx, &dup); !errors.Is(err, domain.ErrEmailAlreadyExists) {
		t.Fatalf("err = %v, want ErrEmailAlreadyExists", err)
	}
	if _, err := ledger.GetByUserID(ctx, dup.ID); !errors.Is(err, domain.ErrWalletNotFound) {
		t.Errorf("register gagal tetap membuat wallet (err=%v)", err)
	}
}

func TestUserRepository_MerchantHasNoWallet(t *testing.T) {
	ctx := context.Background()
	ledger := memory.NewLedger()
	users := memory.NewUserRepository(ledger)

	u := domain.User{Email: "toko@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	if err := users.CreateWithMerchant(ctx, &u, &domain.Merchant{BusinessName: "Toko"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.GetByUserID(ctx, u.ID); !errors.Is(err, domain.ErrWalletNotFound) {
		t.Errorf("merchant tidak boleh punya wallet (err=%v)", err)
	}
}

// Menonaktifkan user (setara UPDATE users) harus terlihat di Wallet.OwnerActive — sama seperti
// JOIN users di query wallet Postgres.
func TestUserRepository_UpdateSyncsWalletOwnerActive(t *testing.T) {
	ctx := context.Background()
	ledger := memory.NewLedger()
	users := memory.NewUserRepository(ledger)
	u := domain.User{Email: "budi@mail.com", PasswordHash: "x", Role: domain.RoleUser}
	if err := users.CreateWithWallet(ctx, &u); err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, false, true} {
		u.IsActive = active
		users.Update(u)
		if w, _ := ledger.GetByUserID(ctx, u.ID); w.OwnerActive != active {
			t.Fatalf("is_active=%v → OwnerActive = %v", active, w.OwnerActive)
		}
	}
}
