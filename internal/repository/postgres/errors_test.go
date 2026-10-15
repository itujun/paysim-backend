package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestIsUniqueViolation(t *testing.T) {
	emailDup := &pgconn.PgError{Code: "23505", ConstraintName: "users_email_key"}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"email duplikat", emailDup, true},
		{"email duplikat ter-wrap", fmt.Errorf("ctx: %w", emailDup), true},
		{"unique constraint lain", &pgconn.PgError{Code: "23505", ConstraintName: "merchants_api_key_hash_key"}, false},
		{"bukan unique violation", &pgconn.PgError{Code: "23514", ConstraintName: "users_email_key"}, false},
		{"CHECK email lowercase (000005)", &pgconn.PgError{Code: "23514", ConstraintName: "chk_users_email_lower"}, false},
		{"error biasa", errors.New("boom"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isUniqueViolation(tc.err, constraintUsersEmail); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestNotFound(t *testing.T) {
	if !errors.Is(notFound(fmt.Errorf("q: %w", pgx.ErrNoRows)), domain.ErrNotFound) {
		t.Fatal("pgx.ErrNoRows harus jadi domain.ErrNotFound")
	}
	other := errors.New("conn reset")
	if !errors.Is(notFound(other), other) {
		t.Fatal("error lain harus diteruskan apa adanya")
	}
}
