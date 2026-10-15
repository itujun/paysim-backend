package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/postgres/sqlcgen"
)

type RefreshTokenRepository struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

var _ domain.RefreshTokenRepository = (*RefreshTokenRepository)(nil)

func NewRefreshTokenRepository(pool *pgxpool.Pool) *RefreshTokenRepository {
	return &RefreshTokenRepository{pool: pool, q: sqlcgen.New(pool)}
}

func (r *RefreshTokenRepository) Create(ctx context.Context, t *domain.RefreshToken) error {
	row, err := r.q.CreateRefreshToken(ctx, toCreateParams(*t))
	if err != nil {
		return fmt.Errorf("postgres: create refresh token: %w", err)
	}
	*t = toDomainRefreshToken(row)
	return nil
}

func (r *RefreshTokenRepository) Rotate(ctx context.Context, oldHash, nextHash string, now time.Time) (domain.RefreshRotation, error) {
	var (
		res domain.RefreshRotation
		// Kegagalan yang mencabut sesi harus MENG-COMMIT pencabutan family sebelum dikembalikan.
		// withTx me-rollback bila fn mengembalikan error, jadi error itu disimpan di variabel ini
		// dan fn mengembalikan nil.
		sessionErr error
	)
	err := withTx(ctx, r.pool, func(q *sqlcgen.Queries) error {
		row, err := q.GetRefreshTokenWithOwnerForUpdate(ctx, oldHash)
		if err != nil {
			return notFound(err)
		}
		old, owner := toDomainRefreshToken(row.RefreshToken), toDomainUser(row.User)

		if err := old.CheckUsable(now, owner); err != nil {
			if !domain.RevokesSession(err) {
				return err // expired: rollback, tidak ada yang perlu diubah
			}
			if err := q.RevokeRefreshTokenFamily(ctx, old.FamilyID); err != nil {
				return fmt.Errorf("postgres: revoke family: %w", err)
			}
			sessionErr = err
			return nil
		}

		if err := q.RevokeRefreshToken(ctx, old.ID); err != nil {
			return fmt.Errorf("postgres: revoke refresh token: %w", err)
		}
		created, err := q.CreateRefreshToken(ctx, toCreateParams(old.Successor(nextHash)))
		if err != nil {
			return fmt.Errorf("postgres: create successor token: %w", err)
		}
		old.Revoked = true
		res = domain.RefreshRotation{Old: old, Next: toDomainRefreshToken(created), Owner: owner}
		return nil
	})
	if err != nil {
		return domain.RefreshRotation{}, err
	}
	if sessionErr != nil {
		return domain.RefreshRotation{}, sessionErr
	}
	return res, nil
}

func (r *RefreshTokenRepository) RevokeFamily(ctx context.Context, familyID uuid.UUID) error {
	if err := r.q.RevokeRefreshTokenFamily(ctx, familyID); err != nil {
		return fmt.Errorf("postgres: revoke family: %w", err)
	}
	return nil
}

func (r *RefreshTokenRepository) RevokeFamilyByTokenHash(ctx context.Context, tokenHash string) error {
	if err := r.q.RevokeRefreshTokenFamilyByHash(ctx, tokenHash); err != nil {
		return fmt.Errorf("postgres: revoke family by hash: %w", err)
	}
	return nil
}

func (r *RefreshTokenRepository) RevokeAllForUser(ctx context.Context, userID uuid.UUID) error {
	if err := r.q.RevokeAllUserRefreshTokens(ctx, userID); err != nil {
		return fmt.Errorf("postgres: revoke all user tokens: %w", err)
	}
	return nil
}

func toCreateParams(t domain.RefreshToken) sqlcgen.CreateRefreshTokenParams {
	return sqlcgen.CreateRefreshTokenParams{
		UserID:    t.UserID,
		FamilyID:  t.FamilyID,
		TokenHash: t.TokenHash,
		ExpiresAt: t.ExpiresAt,
	}
}

func toDomainRefreshToken(r sqlcgen.RefreshToken) domain.RefreshToken {
	return domain.RefreshToken{
		ID:        r.ID,
		UserID:    r.UserID,
		FamilyID:  r.FamilyID,
		TokenHash: r.TokenHash,
		ExpiresAt: r.ExpiresAt,
		Revoked:   r.Revoked,
		CreatedAt: r.CreatedAt,
	}
}
