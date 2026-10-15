package postgres

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/itujun/paysim-backend/internal/domain"
)

func num(i int64, exp int32) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(i), Exp: exp, Valid: true}
}

func bigNum(s string, exp int32) pgtype.Numeric {
	i, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic(s)
	}
	return pgtype.Numeric{Int: i, Exp: exp, Valid: true}
}

func TestToMoney(t *testing.T) {
	valid := []struct {
		name string
		in   pgtype.Numeric
		want domain.Money
	}{
		{"normal 1500.50", num(150050, -2), 150050},
		{"nol Exp 0 (bentuk asli dari pgx)", num(0, 0), 0},
		{"nol Exp -2", num(0, -2), 0},
		{"negatif -12.30", num(-1230, -2), -1230},
		{"Exp 0: 15000", num(15000, 0), 1500000},
		{"Exp -1: 1500.5", num(15005, -1), 150050},
		{"Exp -3 nol di belakang: 1500.500", num(1500500, -3), 150050},
		{"Exp -5 nol di belakang: 1.00000", num(100000, -5), 100},
		{"Exp positif: 15 × 10^3", num(15, 3), 1500000},
		{"batas atas int64 sen", num(math.MaxInt64, -2), math.MaxInt64},
		{"batas bawah int64 sen", num(math.MinInt64, -2), math.MinInt64},
		{"nol dengan Exp ekstrem", num(0, 100000), 0},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := toMoney(tc.in)
			if err != nil || got != tc.want {
				t.Fatalf("toMoney = %d, %v; want %d", got, err, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		in   pgtype.Numeric
	}{
		{"NULL (Valid=false)", pgtype.Numeric{}},
		{"NaN", pgtype.Numeric{NaN: true, Valid: true}},
		{"+Infinity", pgtype.Numeric{InfinityModifier: pgtype.Infinity, Valid: true}},
		{"-Infinity", pgtype.Numeric{InfinityModifier: pgtype.NegativeInfinity, Valid: true}},
		{"Int nil", pgtype.Numeric{Valid: true}},
		{">2 desimal: 1.005", num(1005, -3)},
		{">2 desimal: 0.001", num(1, -3)},
		{"overflow lewat MaxInt64", bigNum("9223372036854775808", -2)},
		{"overflow karena Exp positif", num(1, 17)},
		{"overflow Exp sangat besar", num(1, 1_000_000)},
		{"Exp sangat kecil", num(1, -1_000_000)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := toMoney(tc.in); !errors.Is(err, errInvalidNumeric) {
				t.Fatalf("toMoney = %d, %v; want errInvalidNumeric", got, err)
			}
		})
	}
}

func TestFromMoneyRoundTrip(t *testing.T) {
	for _, m := range []domain.Money{0, 1, 150050, -1230, math.MaxInt64, math.MinInt64} {
		n := fromMoney(m)
		if !n.Valid || n.Exp != -2 {
			t.Fatalf("fromMoney(%d) = %+v; want Valid, Exp -2", m, n)
		}
		if got, err := toMoney(n); err != nil || got != m {
			t.Fatalf("roundtrip %d → %d, %v", m, got, err)
		}
	}
}
