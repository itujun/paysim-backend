package postgres

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/itujun/paysim-backend/internal/domain"
)

// moneyScale = jumlah digit desimal NUMERIC(19,2) = satuan sen pada domain.Money.
const moneyScale = 2

// maxUpShift: 10^19 > MaxInt64, jadi Int≠0 yang digeser ≥19 digit pasti overflow.
// maxDownShift membatasi alokasi big.Int pada Exp yang absurd.
const (
	maxUpShift   = 18
	maxDownShift = 1000
)

var errInvalidNumeric = errors.New("postgres: NUMERIC tidak bisa dikonversi ke Money")

// toMoney mengubah NUMERIC dari pgx (nilai = Int × 10^Exp) menjadi Money (sen).
// pgx tidak menjamin Exp = -2: misalnya 0::numeric(19,2) terbaca sebagai Int=0, Exp=0.
// Karena itu nilai selalu dinormalisasi ke skala 2, bukan sekadar mengambil Int.
func toMoney(n pgtype.Numeric) (domain.Money, error) {
	switch {
	case !n.Valid:
		return 0, fmt.Errorf("%w: NULL", errInvalidNumeric)
	case n.NaN:
		return 0, fmt.Errorf("%w: NaN", errInvalidNumeric)
	case n.InfinityModifier != pgtype.Finite:
		return 0, fmt.Errorf("%w: infinity", errInvalidNumeric)
	case n.Int == nil:
		return 0, fmt.Errorf("%w: Int nil", errInvalidNumeric)
	case n.Int.Sign() == 0:
		return 0, nil
	}

	cents := new(big.Int).Set(n.Int)
	switch shift := int(n.Exp) + moneyScale; {
	case shift > maxUpShift:
		return 0, fmt.Errorf("%w: overflow int64", errInvalidNumeric)
	case shift > 0:
		cents.Mul(cents, pow10(shift))
	case shift < -maxDownShift:
		return 0, fmt.Errorf("%w: Exp %d di luar batas", errInvalidNumeric, n.Exp)
	case shift < 0:
		// Sisa bagi ≠ 0 berarti ada digit bermakna lewat 2 desimal (mis. 1.005) — tolak, jangan dibulatkan.
		var rem big.Int
		cents.QuoRem(cents, pow10(-shift), &rem)
		if rem.Sign() != 0 {
			return 0, fmt.Errorf("%w: lebih dari %d desimal", errInvalidNumeric, moneyScale)
		}
	}

	if !cents.IsInt64() {
		return 0, fmt.Errorf("%w: overflow int64", errInvalidNumeric)
	}
	return domain.Money(cents.Int64()), nil
}

// fromMoney mengubah Money (sen) menjadi NUMERIC berskala 2 untuk parameter query.
func fromMoney(m domain.Money) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(int64(m)), Exp: -moneyScale, Valid: true}
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}
