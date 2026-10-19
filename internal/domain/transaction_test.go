package domain

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestTransactionType_Direction(t *testing.T) {
	want := map[TransactionType]Direction{
		TransactionTopup:          DirectionCredit,
		TransactionTopupSimulated: DirectionCredit,
		TransactionTransferIn:     DirectionCredit,
		TransactionTransferOut:    DirectionDebit,
		TransactionPaymentIn:      DirectionCredit,
		TransactionPaymentOut:     DirectionDebit,
		TransactionRefundIn:       DirectionCredit,
		TransactionRefundOut:      DirectionDebit,
	}
	all := TransactionTypes()
	if len(all) != len(want) {
		t.Fatalf("TransactionTypes() = %v; want %d tipe", all, len(want))
	}
	for _, typ := range all {
		if !typ.Valid() {
			t.Errorf("%q harus valid", typ)
		}
		if got := typ.Direction(); got != want[typ] {
			t.Errorf("%q.Direction() = %q; want %q", typ, got, want[typ])
		}
	}
	if bad := TransactionType("withdraw"); bad.Valid() || bad.Direction() != "" {
		t.Error("tipe di luar CHECK constraint harus tidak valid & tanpa arah")
	}
}

func TestNewWalletEntry(t *testing.T) {
	w := Wallet{ID: uuid.Must(uuid.NewV7()), Balance: 7_500}
	ref := EntryRef{ReferenceID: new(uuid.Must(uuid.NewV7()))}

	tx, err := NewWalletEntry(w, TransactionTransferOut, 2_500, ref)
	if err != nil {
		t.Fatal(err)
	}
	if tx.WalletID == nil || *tx.WalletID != w.ID || tx.MerchantID != nil {
		t.Errorf("pemilik harus wallet saja: %+v", tx)
	}
	if tx.BalanceAfter != w.Balance || tx.Amount != 2_500 || tx.ReferenceID != ref.ReferenceID {
		t.Errorf("field tidak sesuai: %+v", tx)
	}
}

func TestNewMerchantEntry(t *testing.T) {
	m := Merchant{ID: uuid.Must(uuid.NewV7()), Balance: 50_000}
	ref := EntryRef{PaymentRequestID: new(uuid.Must(uuid.NewV7()))}

	tx, err := NewMerchantEntry(m, TransactionPaymentIn, 50_000, ref)
	if err != nil {
		t.Fatal(err)
	}
	if tx.MerchantID == nil || *tx.MerchantID != m.ID || tx.WalletID != nil {
		t.Errorf("pemilik harus merchant saja: %+v", tx)
	}
	if tx.BalanceAfter != 50_000 || tx.PaymentRequestID != ref.PaymentRequestID {
		t.Errorf("field tidak sesuai: %+v", tx)
	}
}

func TestTransaction_Validate(t *testing.T) {
	walletID, merchantID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w := Wallet{ID: walletID, Balance: 100}
	m := Merchant{ID: merchantID, Balance: 100}
	valid := Transaction{WalletID: &walletID, Type: TransactionTopup, Amount: 100, BalanceAfter: 100}

	cases := []struct {
		name  string
		build func() (Transaction, error)
	}{
		{"nol pemilik (wallet tanpa ID)", func() (Transaction, error) {
			return NewWalletEntry(Wallet{}, TransactionTopup, 100, EntryRef{})
		}},
		{"nol pemilik (merchant tanpa ID)", func() (Transaction, error) {
			return NewMerchantEntry(Merchant{}, TransactionPaymentIn, 100, EntryRef{})
		}},
		{"dua pemilik", func() (Transaction, error) {
			tx := valid
			tx.MerchantID = &merchantID
			return tx, tx.Validate()
		}},
		{"pointer pemilik berisi uuid.Nil", func() (Transaction, error) {
			tx := valid
			tx.WalletID = new(uuid.Nil)
			return tx, tx.Validate()
		}},
		{"tipe tidak dikenal", func() (Transaction, error) {
			return NewWalletEntry(w, "withdraw", 100, EntryRef{})
		}},
		{"tipe merchant untuk wallet", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionPaymentIn, 100, EntryRef{})
		}},
		{"tipe wallet untuk merchant", func() (Transaction, error) {
			return NewMerchantEntry(m, TransactionTransferIn, 100, EntryRef{})
		}},
		{"amount nol", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionTopup, 0, EntryRef{})
		}},
		{"amount negatif", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionTopup, -100, EntryRef{})
		}},
		{"balance_after negatif", func() (Transaction, error) {
			return NewWalletEntry(Wallet{ID: walletID, Balance: -1}, TransactionTopup, 100, EntryRef{})
		}}, {"payment_out tanpa invoice", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionPaymentOut, 100, EntryRef{})
		}},
		{"refund_out tanpa invoice", func() (Transaction, error) {
			return NewMerchantEntry(m, TransactionRefundOut, 100, EntryRef{PaymentRequestID: new(uuid.Nil)})
		}},
		{"topup menunjuk invoice", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionTopup, 100, EntryRef{PaymentRequestID: new(merchantID)})
		}},
		{"transfer menunjuk invoice", func() (Transaction, error) {
			return NewWalletEntry(w, TransactionTransferIn, 100, EntryRef{PaymentRequestID: new(merchantID)})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.build(); !errors.Is(err, ErrInvalidTransaction) {
				t.Fatalf("err = %v; want ErrInvalidTransaction", err)
			}
		})
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("entri valid ditolak: %v", err)
	}
	// Semua tipe payment/refund sah bila menunjuk invoice (cermin chk_transactions_payment_request).
	invoice := EntryRef{PaymentRequestID: new(uuid.Must(uuid.NewV7()))}
	for _, typ := range []TransactionType{TransactionPaymentOut, TransactionRefundIn} {
		if _, err := NewWalletEntry(w, typ, 100, invoice); err != nil {
			t.Errorf("%s dengan invoice ditolak: %v", typ, err)
		}
	}
	for _, typ := range []TransactionType{TransactionPaymentIn, TransactionRefundOut} {
		if _, err := NewMerchantEntry(m, typ, 100, invoice); err != nil {
			t.Errorf("%s dengan invoice ditolak: %v", typ, err)
		}
	}
}
