package postgres

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/itujun/paysim-backend/internal/domain"
)

// Kode SQLSTATE & nama constraint yang diterjemahkan ke error domain.
const (
	sqlstateUniqueViolation     = "23505"
	sqlstateForeignKeyViolation = "23503"
	constraintUsersEmail        = "users_email_key" // nama default Postgres untuk UNIQUE(email) di 000001
	// FK default 000009 (payment_requests.merchant_id → merchants).
	constraintPaymentRequestsMerchant = "payment_requests_merchant_id_fkey"
)

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == sqlstateUniqueViolation && pgErr.ConstraintName == constraint
}

func isFKViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == sqlstateForeignKeyViolation && pgErr.ConstraintName == constraint
}

// notFound menerjemahkan pgx.ErrNoRows → domain.ErrNotFound; error lain diteruskan apa adanya.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}
