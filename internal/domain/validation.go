package domain

import (
	"errors"
	"fmt"
)

// ErrValidation membungkus semua kegagalan validasi input di usecase; handler memetakannya ke 400.
var ErrValidation = errors.New("validasi gagal")

// ValidationError membawa field yang salah agar pesan ke client spesifik. Dipakai bersama
// semua usecase (auth, wallet, payment, ...) — satu tipe, satu pemetaan HTTP.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// Invalid membuat ValidationError untuk field dengan pesan terformat.
func Invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: fmt.Sprintf(format, args...)}
}
