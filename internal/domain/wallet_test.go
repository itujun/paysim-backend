package domain

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestWallet_DebitCredit(t *testing.T) {
	cases := []struct {
		name    string
		op      func(*Wallet, Money) error
		balance Money
		amount  Money
		want    Money
		err     error
	}{
		{"debit normal", (*Wallet).Debit, 10_000, 2_500, 7_500, nil},
		{"debit pas habis", (*Wallet).Debit, 10_000, 10_000, 0, nil},
		{"debit kurang 1 sen", (*Wallet).Debit, 10_000, 10_001, 10_000, ErrInsufficientBalance},
		{"debit dari saldo 0", (*Wallet).Debit, 0, 1, 0, ErrInsufficientBalance},
		{"debit nol", (*Wallet).Debit, 10_000, 0, 10_000, ErrInvalidAmount},
		{"debit negatif", (*Wallet).Debit, 10_000, -1, 10_000, ErrInvalidAmount},
		{"credit normal", (*Wallet).Credit, 10_000, 2_500, 12_500, nil},
		{"credit sampai tepat MaxMoney", (*Wallet).Credit, MaxMoney - 5, 5, MaxMoney, nil},
		{"credit lewat MaxMoney 1 sen", (*Wallet).Credit, MaxMoney - 5, 6, MaxMoney - 5, ErrMoneyOverflow},
		{"credit amount raksasa (tidak overflow int64)", (*Wallet).Credit, MaxMoney, MaxMoney, MaxMoney, ErrMoneyOverflow},
		{"credit nol", (*Wallet).Credit, 10_000, 0, 10_000, ErrInvalidAmount},
		{"credit negatif", (*Wallet).Credit, 10_000, -500, 10_000, ErrInvalidAmount},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := Wallet{Balance: tc.balance}
			if err := tc.op(&w, tc.amount); !errors.Is(err, tc.err) {
				t.Fatalf("err = %v; want %v", err, tc.err)
			}
			if w.Balance != tc.want {
				t.Fatalf("balance = %d; want %d (gagal tidak boleh mengubah saldo)", w.Balance, tc.want)
			}
		})
	}
}

func TestMaxMoneyMatchesParseLimit(t *testing.T) {
	if m, err := ParseMoney("9999999999999999.99"); err != nil || m != MaxMoney {
		t.Fatalf("ParseMoney(max) = %d, %v; want MaxMoney", m, err)
	}
}

func TestErrWalletNotFoundIsNotFound(t *testing.T) {
	if !errors.Is(ErrWalletNotFound, ErrNotFound) {
		t.Fatal("ErrWalletNotFound harus cocok dengan ErrNotFound")
	}
}

func TestLockOrder(t *testing.T) {
	a := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	b := uuid.MustParse("7fffffff-0000-0000-0000-000000000000")
	c := uuid.MustParse("ff000000-0000-0000-0000-000000000000") // byte pertama ≥ 0x80: unsigned, bukan signed
	in := []uuid.UUID{c, a, b, a, c}
	got := LockOrder(in...)
	if want := []uuid.UUID{a, b, c}; !slices.Equal(got, want) {
		t.Fatalf("LockOrder = %v; want %v", got, want)
	}
	if in[0] != c {
		t.Fatal("LockOrder tidak boleh mengubah slice input")
	}
	if got := LockOrder(); len(got) != 0 {
		t.Fatalf("LockOrder() = %v; want kosong", got)
	}
}
