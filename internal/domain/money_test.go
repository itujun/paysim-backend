package domain

import (
	"encoding/json"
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

func TestMoneyMarshalJSON(t *testing.T) {
	cases := []struct {
		in   Money
		want string
	}{
		{0, `"0.00"`},
		{5, `"0.05"`}, // sen tunggal tidak boleh jadi "0.5"
		{15000000, `"150000.00"`},
		{MaxMoney, `"9999999999999999.99"`}, // float64 hanya eksak ~15-16 digit → wajib string
		{-25, `"-0.25"`},
	}
	for _, c := range cases {
		// Dibungkus struct (bentuk DTO sebenarnya) & pointer, agar method set value receiver terbukti.
		b, err := json.Marshal(struct {
			V Money  `json:"v"`
			P *Money `json:"p"`
		}{c.in, &c.in})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"v":` + c.want + `,"p":` + c.want + `}`
		if string(b) != want {
			t.Errorf("Marshal(%d) = %s, want %s", int64(c.in), b, want)
		}

		// Client membaca string, bukan number — dan string itu kembali ke nilai yang sama.
		var back struct{ V any }
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		s, ok := back.V.(string)
		if !ok {
			t.Fatalf("Marshal(%d) menghasilkan %T, want string", int64(c.in), back.V)
		}
		if got, err := ParseMoney(s); err != nil || got != c.in {
			t.Errorf("ParseMoney(%q) = %d, %v; want %d", s, got, err, int64(c.in))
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

func TestMoneyUnmarshalJSON(t *testing.T) {
	valid := []struct {
		in   string
		want Money
	}{
		{`"150000.05"`, 15000005},
		{`"0"`, 0},     // format sah; aturan "> 0" milik usecase
		{`"-5"`, -500}, // idem, tanda ditolak di usecase
		{`"9999999999999999.99"`, MaxMoney},
		{`"10"`, 1000}, // escape JSON diurai dulu, bukan dibaca mentah
	}
	for _, c := range valid {
		var got struct{ A Money }
		if err := json.Unmarshal([]byte(`{"A":`+c.in+`}`), &got); err != nil || got.A != c.want {
			t.Errorf("Unmarshal(%s) = %d, %v; want %d", c.in, got.A, err, c.want)
		}
	}

	invalid := []string{
		`150000.05`,              // number JSON: presisi float64 sudah rusak
		`15000`,                  // number bulat pun ditolak — satu bentuk saja
		`null`,                   // tidak boleh diam-diam jadi 0
		`"1e3"`,                  // eksponen
		`"0.001"`,                // > 2 digit desimal
		`"10000000000000000.00"`, // > MaxMoney (17 digit bulat)
		`"99999999999999999999"`, // overflow int64
		`""`, `" 5"`, `"1,000"`, `"+5"`, `true`, `{}`, `["5"]`,
	}
	for _, in := range invalid {
		got := struct{ A Money }{A: 777}
		err := json.Unmarshal([]byte(`{"A":`+in+`}`), &got)
		if !errors.Is(err, ErrInvalidMoney) {
			t.Errorf("Unmarshal(%s) err = %v; want ErrInvalidMoney", in, err)
		}
		if got.A != 777 {
			t.Errorf("Unmarshal(%s) mengubah nilai jadi %d meski gagal", in, got.A)
		}
	}
}
