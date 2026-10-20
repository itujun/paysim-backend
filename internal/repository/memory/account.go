package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

var _ domain.AccountRepository = (*UserRepository)(nil)

func (r *UserRepository) ListAccounts(ctx context.Context, f domain.AccountFilter) ([]domain.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		return nil, fmt.Errorf("memory: list accounts: limit %d tidak valid", f.Limit)
	}
	r.mu.Lock()
	var users []domain.User
	for _, u := range r.users {
		switch {
		case f.Role != nil && u.Role != *f.Role,
			f.EmailContains != "" && !strings.Contains(u.Email, f.EmailContains),
			f.After != nil && compareKey(u.CreatedAt, u.ID, f.After.CreatedAt, f.After.ID) >= 0:
			continue
		}
		users = append(users, u)
	}
	r.mu.Unlock()
	slices.SortFunc(users, func(a, b domain.User) int { return -compareKey(a.CreatedAt, a.ID, b.CreatedAt, b.ID) })
	users = users[:min(f.Limit, len(users))]

	r.ledger.mu.Lock()
	defer r.ledger.mu.Unlock()
	out := make([]domain.Account, len(users))
	for i, u := range users {
		out[i] = domain.Account{User: u}
		if w, err := r.ledger.walletOf(u.ID); err == nil {
			out[i].Wallet = &domain.AccountWallet{ID: w.ID, Balance: w.Balance}
		}
		if m, err := r.ledger.merchantOf(u.ID); err == nil {
			out[i].Merchant = &domain.AccountMerchant{ID: m.ID, BusinessName: m.BusinessName, Balance: m.Balance}
		}
	}
	return out, nil
}

// SetActive: is_active ikut ke wallet/merchant (OwnerActive) seperti JOIN users di Postgres.
// Pencabutan sesi (onDeactivate, dipasang RefreshTokenRepository) dipanggil SETELAH mu dilepas:
// repo refresh token mengunci refresh.mu → users.mu, jadi urutan sebaliknya bisa deadlock.
func (r *UserRepository) SetActive(ctx context.Context, userID uuid.UUID, active bool) (domain.User, error) {
	if err := ctx.Err(); err != nil {
		return domain.User{}, err
	}
	r.mu.Lock()
	u, ok := r.users[userID]
	if !ok {
		r.mu.Unlock()
		return domain.User{}, fmt.Errorf("memory: user %s: %w", userID, domain.ErrNotFound)
	}
	u.IsActive = active
	r.users[userID] = u
	r.ledger.SetOwnerActive(userID, active)
	hooks := slices.Clone(r.onDeactivate)
	r.mu.Unlock()
	if !active {
		for _, revoke := range hooks {
			revoke(userID)
		}
	}
	return u, nil
}

func (r *UserRepository) CreateAdmin(_ context.Context, u *domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u.Role = domain.RoleAdmin
	return r.insert(u)
}
