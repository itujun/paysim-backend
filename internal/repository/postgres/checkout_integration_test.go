//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/payment/paymenttest"
)

func TestCheckoutSuite_Postgres(t *testing.T) { paymenttest.RunCheckoutSuite(t, pgPaymentFixture) }

func TestRefundSuite_Postgres(t *testing.T) { paymenttest.RunRefundSuite(t, pgPaymentFixture) }

func pgPaymentFixture(t *testing.T) paymenttest.Fixture {
	return paymenttest.Fixture{
		Wallet: pgFixture(t),
		Payment: repotest.PaymentFixture{
			Users:     postgres.NewUserRepository(pool),
			Merchants: postgres.NewMerchantRepository(pool),
			Payments:  postgres.NewPaymentRequestRepository(pool),
		},
		MerchantLedger: func(t *testing.T, id uuid.UUID) []domain.Transaction {
			return entriesWhere(t, `merchant_id = $1`, id)
		},
		EntriesOfPayment: func(t *testing.T, id uuid.UUID) []domain.Transaction {
			return entriesWhere(t, `payment_request_id = $1`, id)
		},
	}
}

// entriesWhere: entri ledger (tipe, nominal, saldo) dengan kondisi cond, urut created_at, id.
func entriesWhere(t *testing.T, cond string, arg uuid.UUID) []domain.Transaction {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT id, type, amount::text, balance_after::text FROM transactions WHERE `+cond+` ORDER BY created_at, id`, arg)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []domain.Transaction
	for rows.Next() {
		var (
			e               domain.Transaction
			amount, balance string
		)
		if err := rows.Scan(&e.ID, &e.Type, &amount, &balance); err != nil {
			t.Fatal(err)
		}
		if e.Amount, err = domain.ParseMoney(amount); err != nil {
			t.Fatal(err)
		}
		if e.BalanceAfter, err = domain.ParseMoney(balance); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
