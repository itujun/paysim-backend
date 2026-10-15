package memory

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

type UserRepository struct {
	mu        sync.Mutex
	users     map[uuid.UUID]domain.User
	merchants map[uuid.UUID]domain.Merchant // key: user_id
	wallets   map[uuid.UUID]bool            // user_id yang punya wallet
}

var _ domain.UserRepository = (*UserRepository)(nil)

func NewUserRepository() *UserRepository {
	return &UserRepository{
		users:     map[uuid.UUID]domain.User{},
		merchants: map[uuid.UUID]domain.Merchant{},
		wallets:   map[uuid.UUID]bool{},
	}
}

func (r *UserRepository) CreateWithWallet(_ context.Context, u *domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insert(u); err != nil {
		return err
	}
	r.wallets[u.ID] = true
	return nil
}

func (r *UserRepository) CreateWithMerchant(_ context.Context, u *domain.User, m *domain.Merchant) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insert(u); err != nil {
		return err
	}
	m.ID, m.UserID, m.CreatedAt, m.UpdatedAt = uuid.Must(uuid.NewV7()), u.ID, u.CreatedAt, u.UpdatedAt
	r.merchants[u.ID] = *m
	return nil
}

func (r *UserRepository) GetByEmail(_ context.Context, email string) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if u.Email == email {
			return &u, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *UserRepository) GetByID(_ context.Context, id uuid.UUID) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &u, nil
}

// insert meniru UNIQUE(email) & default kolom di Postgres. Pemanggil memegang mu.
func (r *UserRepository) insert(u *domain.User) error {
	for _, existing := range r.users {
		if existing.Email == u.Email {
			return domain.ErrEmailAlreadyExists
		}
	}
	now := time.Now()
	u.ID, u.IsActive, u.CreatedAt, u.UpdatedAt = uuid.Must(uuid.NewV7()), true, now, now
	r.users[u.ID] = *u
	return nil
}

// ---- Helper khusus test: inspeksi & mengubah state langsung (setara UPDATE manual di DB) ----

// Update mengganti data user ber-ID sama, mis. menonaktifkan akun atau mengganti role.
func (r *UserRepository) Update(u domain.User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.users[u.ID] = u
}

func (r *UserRepository) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.users)
}

func (r *UserRepository) HasWallet(userID uuid.UUID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wallets[userID]
}

func (r *UserRepository) MerchantOf(userID uuid.UUID) (domain.Merchant, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.merchants[userID]
	return m, ok
}

// owner dipakai RefreshTokenRepository untuk meniru JOIN users di dalam transaksi rotasi.
func (r *UserRepository) owner(id uuid.UUID) (domain.User, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	return u, ok
}
