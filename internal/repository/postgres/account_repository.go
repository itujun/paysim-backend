package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

var _ domain.AccountRepository = (*UserRepository)(nil)

// likeEscaper: karakter wildcard LIKE di input admin dicocokkan apa adanya (ESCAPE '\').
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (r *UserRepository) ListAccounts(ctx context.Context, f domain.AccountFilter) ([]domain.Account, error) {
	if f.Limit <= 0 || f.Limit > math.MaxInt32 {
		return nil, fmt.Errorf("postgres: list accounts: limit %d tidak valid", f.Limit)
	}
	p := sqlcgen.ListAccountsParams{RowLimit: int32(f.Limit)}
	if f.Role != nil {
		p.Role = pgtype.Text{String: string(*f.Role), Valid: true}
	}
	if f.EmailContains != "" {
		p.EmailPattern = "%" + likeEscaper.Replace(f.EmailContains) + "%"
	}
	if f.After != nil {
		p.CursorAt, p.CursorID = &f.After.CreatedAt, f.After.ID
	}
	rows, err := r.q.ListAccounts(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("postgres: list accounts: %w", err)
	}
	out := make([]domain.Account, len(rows))
	for i, row := range rows {
		a := domain.Account{User: domain.User{
			ID: row.ID, Email: row.Email, Role: domain.Role(row.Role), IsActive: row.IsActive,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		}}
		if row.WalletID != nil {
			b, err := toMoney(row.WalletBalance)
			if err != nil {
				return nil, fmt.Errorf("postgres: wallet balance %s: %w", *row.WalletID, err)
			}
			a.Wallet = &domain.AccountWallet{ID: *row.WalletID, Balance: b}
		}
		if row.MerchantID != nil {
			b, err := toMoney(row.MerchantBalance)
			if err != nil {
				return nil, fmt.Errorf("postgres: merchant balance %s: %w", *row.MerchantID, err)
			}
			a.Merchant = &domain.AccountMerchant{ID: *row.MerchantID, BusinessName: row.MerchantBusinessName.String, Balance: b}
		}
		out[i] = a
	}
	return out, nil
}

func (r *UserRepository) SetActive(ctx context.Context, userID uuid.UUID, active bool) (domain.User, error) {
	var u domain.User
	err := withTx(ctx, r.pool, func(q *sqlcgen.Queries) error {
		// users dikunci lebih dulu: serial dengan Rotate/logout milik user yang sama, sehingga token
		// hasil rotasi yang baru commit ikut tercabut (urutan users → refresh_tokens).
		if _, err := q.LockUserByID(ctx, userID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrNotFound
			}
			return err
		}
		row, err := q.SetUserActive(ctx, sqlcgen.SetUserActiveParams{ID: userID, IsActive: active})
		if err != nil {
			return err
		}
		if !active {
			if err := q.RevokeAllUserRefreshTokens(ctx, userID); err != nil {
				return err
			}
		}
		u = toDomainUser(row)
		return nil
	})
	if err != nil {
		return domain.User{}, fmt.Errorf("postgres: set user %s active=%v: %w", userID, active, err)
	}
	return u, nil
}

func (r *UserRepository) CreateAdmin(ctx context.Context, u *domain.User) error {
	u.Role = domain.RoleAdmin
	row, err := createUser(ctx, r.q, u)
	if err != nil {
		return err
	}
	*u = toDomainUser(row)
	return nil
}
