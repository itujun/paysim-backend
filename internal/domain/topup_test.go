package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewTopup(t *testing.T) {
	walletID := uuid.Must(uuid.NewV7())
	now := time.Date(2026, 10, 16, 4, 30, 0, 0, time.UTC)

	tp, err := NewTopup(walletID, 50_000_00, now)
	if err != nil {
		t.Fatal(err)
	}
	if tp.ID.Version() != 7 || tp.OrderID != tp.ID.String() || len(tp.OrderID) > 50 {
		t.Errorf("ID=%s OrderID=%s; want UUIDv7 dan order_id = id (≤ 50 karakter)", tp.ID, tp.OrderID)
	}
	if tp.WalletID != walletID || tp.Amount != 50_000_00 || tp.Status != TopupPending ||
		!tp.CreatedAt.Equal(now) || !tp.UpdatedAt.Equal(now) || tp.SnapToken != nil || tp.SettledAt != nil {
		t.Errorf("topup = %+v", tp)
	}

	for amount, want := range map[Money]error{0: ErrInvalidAmount, -100: ErrInvalidAmount, 10_000_50: ErrTopupNotWhole, 1: ErrTopupNotWhole} {
		if _, err := NewTopup(walletID, amount, now); !errors.Is(err, want) {
			t.Errorf("NewTopup(%s) err = %v; want %v", amount, err, want)
		}
	}
}
