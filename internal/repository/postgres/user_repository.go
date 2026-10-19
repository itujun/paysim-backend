package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

type UserRepository struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

var _ domain.UserRepository = (*UserRepository)(nil)

func NewUserRepository(pool *pgxpool.Pool) *UserRepository {
	return &UserRepository{pool: pool, q: sqlcgen.New(pool)}
}

func (r *UserRepository) CreateWithWallet(ctx context.Context, u *domain.User) error {
	return withTx(ctx, r.pool, func(q *sqlcgen.Queries) error {
		row, err := createUser(ctx, q, u)
		if err != nil {
			return err
		}
		if _, err := q.CreateWallet(ctx, row.ID); err != nil {
			return fmt.Errorf("postgres: create wallet: %w", err)
		}
		*u = toDomainUser(row)
		return nil
	})
}

func (r *UserRepository) CreateWithMerchant(ctx context.Context, u *domain.User, m *domain.Merchant) error {
	return withTx(ctx, r.pool, func(q *sqlcgen.Queries) error {
		userRow, err := createUser(ctx, q, u)
		if err != nil {
			return err
		}
		merchantRow, err := q.CreateMerchant(ctx, sqlcgen.CreateMerchantParams{
			UserID:           userRow.ID,
			BusinessName:     m.BusinessName,
			ApiKeyHash:       m.APIKeyHash,
			CallbackUrl:      m.CallbackURL,
			WebhookSecretEnc: m.WebhookSecretEnc,
		})
		if err != nil {
			return fmt.Errorf("postgres: create merchant: %w", err)
		}
		merchant, err := toDomainMerchant(merchantRow)
		if err != nil {
			return err
		}
		*u, *m = toDomainUser(userRow), merchant
		return nil
	})
}

func (r *UserRepository) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	row, err := r.q.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, notFound(err)
	}
	u := toDomainUser(row)
	return &u, nil
}

func (r *UserRepository) GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	row, err := r.q.GetUserByID(ctx, id)
	if err != nil {
		return nil, notFound(err)
	}
	u := toDomainUser(row)
	return &u, nil
}

// createUser dipakai bersama oleh kedua alur register (DRY) dan menerjemahkan
// pelanggaran UNIQUE(email) menjadi domain.ErrEmailAlreadyExists.
func createUser(ctx context.Context, q *sqlcgen.Queries, u *domain.User) (sqlcgen.User, error) {
	row, err := q.CreateUser(ctx, sqlcgen.CreateUserParams{
		Email:        u.Email,
		PasswordHash: u.PasswordHash,
		Role:         string(u.Role),
	})
	if isUniqueViolation(err, constraintUsersEmail) {
		return sqlcgen.User{}, domain.ErrEmailAlreadyExists
	}
	if err != nil {
		return sqlcgen.User{}, fmt.Errorf("postgres: create user: %w", err)
	}
	return row, nil
}

func toDomainUser(r sqlcgen.User) domain.User {
	return domain.User{
		ID:           r.ID,
		Email:        r.Email,
		PasswordHash: r.PasswordHash,
		Role:         domain.Role(r.Role), // dijamin valid oleh CHECK constraint
		IsActive:     r.IsActive,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
	}
}

func toDomainMerchant(r sqlcgen.Merchant) (domain.Merchant, error) {
	balance, err := toMoney(r.Balance)
	if err != nil {
		return domain.Merchant{}, fmt.Errorf("postgres: merchant %s balance: %w", r.ID, err)
	}
	return domain.Merchant{
		ID:           r.ID,
		UserID:       r.UserID,
		BusinessName: r.BusinessName,
		APIKeyHash:   r.ApiKeyHash,
		CallbackURL:  r.CallbackUrl,
		// nil (bukan slice kosong) untuk NULL: "belum punya secret".
		WebhookSecretEnc: r.WebhookSecretEnc,
		Balance:          balance,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
	}, nil
}
