package domain

import (
	"errors"
	"testing"
)

func TestParseMoney(t *testing.T) {
	valid := []struct {
		in   string
		want Money
	}{
		{"0", 0},
		{"15000", 1500000},
		{"15000.5", 1500050},
		{"15000.05", 1500005},
		{"-0.25", -25},
		{"9999999999999999.99", 999999999999999999},
	}
	for _, tc := range valid {
		got, err := ParseMoney(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseMoney(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}

	invalid := []string{"", "-", ".5", "1.", "1.234", "1e3", "1,000", "abc", " 1", "--1", "10000000000000000"}
	for _, in := range invalid {
		if _, err := ParseMoney(in); !errors.Is(err, ErrInvalidMoney) {
			t.Errorf("ParseMoney(%q) err = %v; want ErrInvalidMoney", in, err)
		}
	}
}

func TestMoneyStringRoundTrip(t *testing.T) {
	for _, s := range []string{"0.00", "0.05", "1500.50", "-12.30", "9999999999999999.99"} {
		m, err := ParseMoney(s)
		if err != nil {
			t.Fatalf("ParseMoney(%q): %v", s, err)
		}
		if got := m.String(); got != s {
			t.Errorf("roundtrip %q → %q", s, got)
		}
	}
}

func TestRoleValid(t *testing.T) {
	for _, r := range []Role{RoleUser, RoleMerchant, RoleAdmin} {
		if !r.Valid() {
			t.Errorf("%q harus valid", r)
		}
	}
	if Role("superadmin").Valid() || Role("").Valid() {
		t.Error("role di luar CHECK constraint harus tidak valid")
	}
}
