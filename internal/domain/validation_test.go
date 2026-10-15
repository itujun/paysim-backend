package domain

import (
	"errors"
	"testing"
)

func TestValidationError_Message(t *testing.T) {
	err := Invalid("password", "panjang minimal %d", 8)
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Field != "password" || err.Error() != "password: panjang minimal 8" || !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %q, Is(ErrValidation) = %v", err, errors.Is(err, ErrValidation))
	}
}
