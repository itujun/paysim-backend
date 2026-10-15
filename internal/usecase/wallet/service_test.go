package wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

func TestGetBalance_ReturnsOwnWallet(t *testing.T) {
	ledger := memory.NewLedger()
	userID := uuid.Must(uuid.NewV7())
	want := ledger.AddWallet(userID, 150_000_00)
	ledger.AddWallet(uuid.Must(uuid.NewV7()), 1_00) // wallet user lain tidak boleh tertukar

	got, err := NewService(Deps{Wallets: ledger}).GetBalance(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || got.Balance != 150_000_00 {
		t.Errorf("got %+v, want wallet %s saldo 150000.00", got, want.ID)
	}
}

// Wallet tidak ada = inkonsistensi data → error internal, tidak boleh lolos sebagai not-found
// (yang akan terpetakan ke 404 dan menyembunyikan bug).
func TestGetBalance_MissingWalletIsInternal(t *testing.T) {
	_, err := NewService(Deps{Wallets: memory.NewLedger()}).GetBalance(context.Background(), uuid.Must(uuid.NewV7()))
	if !errors.Is(err, ErrWalletMissing) {
		t.Fatalf("err = %v, want ErrWalletMissing", err)
	}
	if errors.Is(err, domain.ErrNotFound) {
		t.Error("error masih membungkus domain.ErrNotFound — bisa terpetakan ke 404")
	}
}

type failingReader struct{ err error }

func (f failingReader) GetByUserID(context.Context, uuid.UUID) (domain.Wallet, error) {
	return domain.Wallet{}, f.err
}

func TestGetBalance_RepositoryErrorPropagates(t *testing.T) {
	for _, want := range []error{errors.New("db down"), context.DeadlineExceeded} {
		_, err := NewService(Deps{Wallets: failingReader{want}}).GetBalance(context.Background(), uuid.Must(uuid.NewV7()))
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	}
}
