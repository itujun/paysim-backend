package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Money adalah nominal rupiah dalam satuan sen (2 desimal), sesuai NUMERIC(19,2) di database.
// Memakai integer agar aritmetika uang eksak — float dilarang untuk uang.
// Bagian bulat dibatasi 16 digit (< 10^16 rupiah) agar selalu muat di int64 (±9,2·10^18 sen);
// NUMERIC(19,2) sebenarnya sampai 17 digit, tapi rentang itu tidak realistis untuk saldo.
type Money int64

const maxIntDigits = 16

// MaxMoney adalah nominal terbesar yang bisa di-parse (9999999999999999.99).
const MaxMoney Money = 999_999_999_999_999_999

var ErrInvalidMoney = errors.New("domain: format nominal tidak valid")

// ParseMoney mengubah string desimal ("15000", "15000.5", "-0.25") menjadi Money.
// Ditolak: lebih dari 2 digit desimal, notasi eksponen, pemisah ribuan, string kosong.
func ParseMoney(s string) (Money, error) {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")

	intPart, fracPart, hasDot := strings.Cut(s, ".")
	if intPart == "" || len(fracPart) > 2 || (hasDot && fracPart == "") ||
		!isDigits(intPart) || !isDigits(fracPart) || len(intPart) > maxIntDigits {
		return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, s)
	}
	fracPart += strings.Repeat("0", 2-len(fracPart))

	n, err := strconv.ParseInt(intPart+fracPart, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", ErrInvalidMoney, s)
	}
	if neg {
		n = -n
	}
	return Money(n), nil
}

// String selalu menghasilkan 2 digit desimal, mis. Money(150050) → "1500.50".
// Format ini juga yang dikirim ke kolom NUMERIC(19,2).
func (m Money) String() string {
	sign, v := "", int64(m)
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// MarshalJSON menulis Money sebagai STRING desimal ("150000.00"), bukan number JSON:
// number dibaca client JavaScript sebagai float64 yang tidak eksak untuk nilai besar/sen.
// Ini satu-satunya tempat format uang di response API — handler cukup memakai tipe Money
// di DTO, tanpa memformat sendiri.
func (m Money) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, m.String()), nil
}

// UnmarshalJSON hanya menerima STRING desimal ("150000.05"), lewat ParseMoney (satu sumber
// aturan format & MaxMoney). Number JSON ditolak: decoder sudah membacanya sebagai float64,
// presisi rusak sebelum sampai ke sini. null juga ditolak (encoding/json memanggil
// UnmarshalJSON untuk null) agar nominal tidak diam-diam jadi 0. Tanda & nol tidak ditolak di
// sini — itu aturan bisnis per operasi (mis. transfer wajib > 0), divalidasi di usecase.
func (m *Money) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '"' {
		return fmt.Errorf("%w: harus string desimal, bukan %s", ErrInvalidMoney, b)
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidMoney, err)
	}
	v, err := ParseMoney(s)
	if err != nil {
		return err
	}
	*m = v
	return nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
