package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestListForMerchant(t *testing.T) {
	e := newEnv(t, Config{})
	m, other := e.merchant(t), e.merchant(t)
	for range 5 {
		if _, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: m.UserID, Amount: 1_00, ExpiresIn: ptr(int64(300))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Create(context.Background(), CreateInput{MerchantUserID: other.UserID, Amount: 1_00}); err != nil {
		t.Fatal(err)
	}

	first, err := e.svc.ListForMerchant(context.Background(), ListInput{MerchantUserID: m.UserID, Limit: ptr(3)})
	if err != nil || len(first.Items) != 3 || first.NextCursor == "" {
		t.Fatalf("halaman 1: %d item, next %q, err %v", len(first.Items), first.NextCursor, err)
	}
	second, err := e.svc.ListForMerchant(context.Background(), ListInput{MerchantUserID: m.UserID, Limit: ptr(3), Cursor: first.NextCursor})
	if err != nil || len(second.Items) != 2 || second.NextCursor != "" {
		t.Fatalf("halaman 2: %d item, next %q, err %v", len(second.Items), second.NextCursor, err)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range append(first.Items, second.Items...) {
		if it.MerchantID != m.ID || seen[it.ID] {
			t.Fatalf("item salah/duplikat: %+v", it)
		}
		seen[it.ID] = true
	}

	// Status efektif: pending yang lewat batas tampil expired (scanner belum jalan).
	e.svc.now = func() time.Time { return fixedNow.Add(10 * time.Minute) }
	res, _ := e.svc.ListForMerchant(context.Background(), ListInput{MerchantUserID: m.UserID})
	for _, it := range res.Items {
		if it.Status != domain.PaymentExpired {
			t.Fatalf("status efektif = %s; want expired", it.Status)
		}
	}
	if stored, _ := e.ledger.PaymentRequests().Get(res.Items[0].ID); stored.Status != domain.PaymentPending {
		t.Error("daftar mengubah data tersimpan")
	}
}

func TestListForMerchant_Validation(t *testing.T) {
	e := newEnv(t, Config{})
	m := e.merchant(t)
	for name, in := range map[string]ListInput{
		"limit 0":      {MerchantUserID: m.UserID, Limit: ptr(0)},
		"limit 101":    {MerchantUserID: m.UserID, Limit: ptr(101)},
		"cursor rusak": {MerchantUserID: m.UserID, Cursor: "!!"},
	} {
		if _, err := e.svc.ListForMerchant(context.Background(), in); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.ListForMerchant(context.Background(), ListInput{MerchantUserID: uuid.Must(uuid.NewV7())}); !errors.Is(err, ErrMerchantMissing) {
		t.Errorf("merchant hilang: %v", err)
	}
}
