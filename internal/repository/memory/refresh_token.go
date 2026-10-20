package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RefreshTokenRepository: mutex menggantikan peran SELECT ... FOR UPDATE di Postgres —
// seluruh Rotate berjalan eksklusif, jadi dua rotasi token yang sama tidak bisa sama-sama sukses.
type RefreshTokenRepository struct {
	mu     sync.Mutex
	tokens []domain.RefreshToken
	users  *UserRepository // pemilik dibaca di dalam "transaksi", setara JOIN users
}

var _ domain.RefreshTokenRepository = (*RefreshTokenRepository)(nil)

func NewRefreshTokenRepository(users *UserRepository) *RefreshTokenRepository {
	r := &RefreshTokenRepository{users: users}
	users.mu.Lock()
	users.onDeactivate = append(users.onDeactivate, func(id uuid.UUID) {
		_ = r.RevokeAllForUser(context.Background(), id)
	})
	users.mu.Unlock()
	return r
}

func (r *RefreshTokenRepository) Create(_ context.Context, t *domain.RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.insert(t)
	return nil
}

func (r *RefreshTokenRepository) Rotate(_ context.Context, oldHash, nextHash string, now time.Time) (domain.RefreshRotation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	i := r.indexOf(oldHash)
	if i < 0 {
		return domain.RefreshRotation{}, domain.ErrNotFound
	}
	old := r.tokens[i]
	owner, ok := r.users.owner(old.UserID)
	if !ok {
		return domain.RefreshRotation{}, domain.ErrNotFound // FK menjamin ini tidak terjadi di Postgres
	}

	if err := old.CheckUsable(now, owner); err != nil {
		if domain.RevokesSession(err) {
			r.revokeWhere(func(t domain.RefreshToken) bool { return t.FamilyID == old.FamilyID })
		}
		return domain.RefreshRotation{}, err
	}

	r.tokens[i].Revoked, old.Revoked = true, true
	next := old.Successor(nextHash)
	r.insert(&next)
	return domain.RefreshRotation{Old: old, Next: next, Owner: owner}, nil
}

func (r *RefreshTokenRepository) RevokeFamily(_ context.Context, familyID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeWhere(func(t domain.RefreshToken) bool { return t.FamilyID == familyID })
	return nil
}

func (r *RefreshTokenRepository) RevokeFamilyByTokenHash(_ context.Context, tokenHash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexOf(tokenHash); i >= 0 {
		family := r.tokens[i].FamilyID
		r.revokeWhere(func(t domain.RefreshToken) bool { return t.FamilyID == family })
	}
	return nil
}

func (r *RefreshTokenRepository) RevokeAllForUser(_ context.Context, userID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeWhere(func(t domain.RefreshToken) bool { return t.UserID == userID })
	return nil
}

// Pemanggil helper di bawah memegang mu.

func (r *RefreshTokenRepository) insert(t *domain.RefreshToken) {
	t.ID, t.CreatedAt = uuid.Must(uuid.NewV7()), time.Now()
	r.tokens = append(r.tokens, *t)
}

func (r *RefreshTokenRepository) indexOf(hash string) int {
	return slices.IndexFunc(r.tokens, func(t domain.RefreshToken) bool { return t.TokenHash == hash })
}

func (r *RefreshTokenRepository) revokeWhere(match func(domain.RefreshToken) bool) {
	for i := range r.tokens {
		if match(r.tokens[i]) {
			r.tokens[i].Revoked = true
		}
	}
}

// ---- Helper khusus test ----

// Tokens mengembalikan salinan semua token, urut sesuai pembuatan (append-only).
func (r *RefreshTokenRepository) Tokens() []domain.RefreshToken {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.tokens)
}

// ByHash mengembalikan token ber-hash tertentu (ok=false jika tidak ada).
func (r *RefreshTokenRepository) ByHash(hash string) (domain.RefreshToken, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexOf(hash); i >= 0 {
		return r.tokens[i], true
	}
	return domain.RefreshToken{}, false
}
