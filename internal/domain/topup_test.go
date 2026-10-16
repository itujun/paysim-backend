package domain

import (
	"errors"
	"strings"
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

func TestTopupApply(t *testing.T) {
	now := time.Date(2026, 10, 16, 5, 0, 0, 0, time.UTC)
	settled := now.Add(-time.Hour)
	for _, tc := range []struct {
		from, to    TopupStatus
		wantChanged bool
		wantErr     error
	}{
		// dari pending: hanya status final yang mengubah
		{TopupPending, TopupPending, false, nil},
		{TopupPending, TopupSuccess, true, nil},
		{TopupPending, TopupFailed, true, nil},
		{TopupPending, TopupExpired, true, nil},
		// duplikat
		{TopupSuccess, TopupSuccess, false, nil},
		{TopupFailed, TopupFailed, false, nil},
		{TopupExpired, TopupExpired, false, nil},
		// pending terlambat setelah final
		{TopupSuccess, TopupPending, false, nil},
		{TopupFailed, TopupPending, false, nil},
		// final ↔ final tanpa uang: no-op
		{TopupFailed, TopupExpired, false, nil},
		{TopupExpired, TopupFailed, false, nil},
		// final ↔ final yang melibatkan uang: konflik (wajib rekonsiliasi)
		{TopupFailed, TopupSuccess, false, ErrTopupStatusConflict},
		{TopupExpired, TopupSuccess, false, ErrTopupStatusConflict},
		{TopupSuccess, TopupFailed, false, ErrTopupStatusConflict},
		{TopupSuccess, TopupExpired, false, ErrTopupStatusConflict},
	} {
		t.Run(string(tc.from)+"→"+string(tc.to), func(t *testing.T) {
			tp := Topup{Status: tc.from, UpdatedAt: settled}
			if tc.from == TopupSuccess {
				tp.SettledAt = &settled
			}
			before := tp
			changed, err := tp.Apply(tc.to, now)
			if changed != tc.wantChanged || !errors.Is(err, tc.wantErr) {
				t.Fatalf("changed=%v err=%v; want %v %v", changed, err, tc.wantChanged, tc.wantErr)
			}
			if !changed {
				if tp.Status != before.Status || tp.SettledAt != before.SettledAt || !tp.UpdatedAt.Equal(before.UpdatedAt) {
					t.Errorf("topup berubah walau changed=false: %+v", tp)
				}
				return
			}
			if tp.Status != tc.to || !tp.UpdatedAt.Equal(now) {
				t.Errorf("topup = %+v; want status %s updated_at now", tp, tc.to)
			}
			if (tp.SettledAt != nil) != (tc.to == TopupSuccess) || (tp.SettledAt != nil && !tp.SettledAt.Equal(now)) {
				t.Errorf("SettledAt = %v; want terisi now ⇔ success", tp.SettledAt)
			}
		})
	}

	if _, err := (&Topup{Status: TopupPending}).Apply("paid", now); err == nil {
		t.Error("status tidak dikenal diterima")
	}
}

func TestNewSimulatedTopup(t *testing.T) {
	walletID := uuid.Must(uuid.NewV7())
	now := time.Date(2026, 10, 16, 5, 0, 0, 0, time.UTC)
	ref := uuid.Must(uuid.NewV7())
	tp, err := NewSimulatedTopup(walletID, 50_000_00, now, ref)
	if err != nil {
		t.Fatal(err)
	}
	// order_id dari reference (deterministik dari Idempotency-Key), bukan dari ID baris.
	wantOrder := "SIM-" + strings.ReplaceAll(ref.String(), "-", "")
	if tp.OrderID != wantOrder || len(tp.OrderID) != 36 || tp.ID == ref {
		t.Errorf("OrderID = %q, ID = %s; want %q (36 karakter) dan ID UUIDv7 baru", tp.OrderID, tp.ID, wantOrder)
	}
	if again, _ := NewSimulatedTopup(walletID, 50_000_00, now, ref); again.OrderID != tp.OrderID || again.ID == tp.ID {
		t.Errorf("reference sama: order_id %q vs %q (harus sama), ID harus beda", again.OrderID, tp.OrderID)
	}
	if _, err := NewSimulatedTopup(walletID, 50_000_00, now, uuid.Nil); err == nil {
		t.Error("reference kosong diterima")
	}
	if tp.Source != TopupSourceSimulated || tp.Status != TopupPending || tp.WalletID != walletID || tp.Amount != 50_000_00 {
		t.Errorf("topup = %+v", tp)
	}
	if mt, _ := NewTopup(walletID, 50_000_00, now); mt.Source != TopupSourceMidtrans {
		t.Errorf("NewTopup source = %q; want midtrans", mt.Source)
	}
	if _, err := NewSimulatedTopup(walletID, 10_000_50, now, ref); !errors.Is(err, ErrTopupNotWhole) {
		t.Errorf("err = %v; want ErrTopupNotWhole", err)
	}
}

func TestTopupSourceLedgerType(t *testing.T) {
	for src, want := range map[TopupSource]TransactionType{
		TopupSourceMidtrans: TransactionTopup, TopupSourceSimulated: TransactionTopupSimulated, "manual": "",
	} {
		if got := src.LedgerType(); got != want {
			t.Errorf("%q.LedgerType() = %q; want %q", src, got, want)
		}
	}
}

// Waktu entitas = presisi TIMESTAMPTZ: response pertama sama dengan pembacaan ulang dari DB.
func TestTopupTimesHaveDBPrecision(t *testing.T) {
	now := time.Date(2026, 10, 16, 5, 0, 0, 123456789, time.UTC)
	tp, err := NewTopup(uuid.Must(uuid.NewV7()), 50_000_00, now)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 10, 16, 5, 0, 0, 123456000, time.UTC)
	if !tp.CreatedAt.Equal(want) || !tp.UpdatedAt.Equal(want) {
		t.Errorf("created_at=%v updated_at=%v; want %v (dipotong ke µs)", tp.CreatedAt, tp.UpdatedAt, want)
	}
	if _, err := tp.Apply(TopupSuccess, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if want := want.Add(time.Second); !tp.SettledAt.Equal(want) || !tp.UpdatedAt.Equal(want) {
		t.Errorf("settled_at=%v updated_at=%v; want %v", tp.SettledAt, tp.UpdatedAt, want)
	}
}
