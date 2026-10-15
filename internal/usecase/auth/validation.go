package auth

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrValidation membungkus semua kegagalan validasi input; handler memetakannya ke 400.
var ErrValidation = errors.New("validasi gagal")

// ValidationError membawa field yang salah agar pesan ke client spesifik.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }
func (e *ValidationError) Unwrap() error { return ErrValidation }

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: fmt.Sprintf(format, args...)}
}

const (
	maxEmailLen       = 254 // batas praktis RFC 5321
	minPasswordLen    = 8
	maxPasswordLen    = 128 // batas atas mencegah DoS lewat hashing input raksasa
	maxBusinessName   = 100
	maxCallbackURLLen = 2048
)

// firstError mengembalikan error validasi pertama (urutan = urutan field di form),
// agar client menerima satu pesan yang jelas.
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// normalizeEmail: trim + lowercase, supaya "Budi@Mail.com" dan "budi@mail.com" dianggap
// akun yang sama (UNIQUE di DB bersifat case-sensitive).
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(email string) error {
	if email == "" {
		return invalid("email", "wajib diisi")
	}
	// Address harus sama persis dengan input: menolak bentuk "Nama <a@b.c>".
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > maxEmailLen {
		return invalid("email", "format email tidak valid")
	}
	return nil
}

func validatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < minPasswordLen || n > maxPasswordLen {
		return invalid("password", "panjang harus %d-%d karakter", minPasswordLen, maxPasswordLen)
	}
	var hasLetter, hasDigit bool
	for _, r := range pw {
		hasLetter = hasLetter || unicode.IsLetter(r)
		hasDigit = hasDigit || unicode.IsDigit(r)
	}
	if !hasLetter || !hasDigit {
		return invalid("password", "harus mengandung huruf dan angka")
	}
	return nil
}

func validateBusinessName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > maxBusinessName {
		return invalid("business_name", "wajib diisi, maksimal %d karakter", maxBusinessName)
	}
	return nil
}

func (s *Service) validateCallbackURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > maxCallbackURLLen || u.User != nil {
		return invalid("callback_url", "harus URL absolut yang valid")
	}
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && !s.cfg.RequireHTTPSCallback:
		return nil
	case u.Scheme == "http":
		return invalid("callback_url", "wajib https")
	default:
		return invalid("callback_url", "skema harus http atau https")
	}
}
