package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
		if _, err := q.LockUserByRefreshTokenHash(ctx, oldHash); err != nil {
			return notFound(err)
		}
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

// RevokeFamilyByTokenHash & RevokeAllForUser mengunci baris users lebih dulu (serial dengan
// Rotate milik user yang sama), lalu UPDATE membaca snapshot baru — token pengganti hasil rotasi
// yang baru commit ikut tercabut. Pemilik tidak ada = tidak ada yang dicabut (idempoten).
func (r *RefreshTokenRepository) RevokeFamilyByTokenHash(ctx context.Context, tokenHash string) error {
	err := withUserLock(ctx, r.pool,
		func(q *sqlcgen.Queries) (uuid.UUID, error) { return q.LockUserByRefreshTokenHash(ctx, tokenHash) },
		func(q *sqlcgen.Queries) error { return q.RevokeRefreshTokenFamilyByHash(ctx, tokenHash) })
	if err != nil {
		return fmt.Errorf("postgres: revoke family by hash: %w", err)
	}
	return nil
}

func (r *RefreshTokenRepository) RevokeAllForUser(ctx context.Context, userID uuid.UUID) error {
	err := withUserLock(ctx, r.pool,
		func(q *sqlcgen.Queries) (uuid.UUID, error) { return q.LockUserByID(ctx, userID) },
		func(q *sqlcgen.Queries) error { return q.RevokeAllUserRefreshTokens(ctx, userID) })
	if err != nil {
		return fmt.Errorf("postgres: revoke all user tokens: %w", err)
	}
	return nil
}

// withUserLock: satu tx — lock baris users, lalu revoke. Baris users tidak ada → no-op.
func withUserLock(ctx context.Context, pool *pgxpool.Pool, lock func(*sqlcgen.Queries) (uuid.UUID, error), revoke func(*sqlcgen.Queries) error) error {
	return withTx(ctx, pool, func(q *sqlcgen.Queries) error {
		_, err := lock(q)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return revoke(q)
	})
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
