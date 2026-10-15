package auth

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// fakeHasher: deterministik & instan (Argon2 asli diuji di pkg/password).
// Meniru kontrak semaphore: ctx yang sudah selesai → ctx.Err().
// verified mencatat hash apa saja yang di-Verify (untuk membuktikan dummy hash dipakai).
type fakeHasher struct {
	mu       sync.Mutex
	verified []string
}

func (*fakeHasher) Hash(ctx context.Context, plain string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "hashed:" + plain, nil
}

func (h *fakeHasher) Verify(ctx context.Context, plain, encoded string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.verified = append(h.verified, encoded)
	return encoded == "hashed:"+plain, nil
}

// fakeTokenIssuer menghasilkan token yang mudah diperiksa: "access:<userID>:<role>".
type fakeTokenIssuer struct{ exp time.Time }

func (f fakeTokenIssuer) Issue(userID uuid.UUID, role string) (string, time.Time, error) {
	return "access:" + userID.String() + ":" + role, f.exp, nil
}

type fakeRefreshRepo struct {
	mu     sync.Mutex
	tokens []domain.RefreshToken
}

func (r *fakeRefreshRepo) Create(_ context.Context, t *domain.RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.ID, t.CreatedAt = uuid.Must(uuid.NewV7()), time.Now()
	r.tokens = append(r.tokens, *t)
	return nil
}

// fakeUserRepo meniru perilaku penting repository asli: email unik & pengisian ID/timestamp.
type fakeUserRepo struct {
	mu        sync.Mutex
	users     map[string]domain.User // key: email
	merchants map[uuid.UUID]domain.Merchant
	wallets   map[uuid.UUID]bool // user_id yang punya wallet
	err       error              // jika di-set, semua Create gagal dengan error ini
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{
		users:     map[string]domain.User{},
		merchants: map[uuid.UUID]domain.Merchant{},
		wallets:   map[uuid.UUID]bool{},
	}
}

func (r *fakeUserRepo) insertUser(u *domain.User) error {
	if r.err != nil {
		return r.err
	}
	if _, ok := r.users[u.Email]; ok {
		return domain.ErrEmailAlreadyExists
	}
	now := time.Now()
	u.ID, u.IsActive, u.CreatedAt, u.UpdatedAt = uuid.Must(uuid.NewV7()), true, now, now
	r.users[u.Email] = *u
	return nil
}

func (r *fakeUserRepo) CreateWithWallet(_ context.Context, u *domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insertUser(u); err != nil {
		return err
	}
	r.wallets[u.ID] = true
	return nil
}

func (r *fakeUserRepo) CreateWithMerchant(_ context.Context, u *domain.User, m *domain.Merchant) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insertUser(u); err != nil {
		return err
	}
	m.ID, m.UserID, m.CreatedAt, m.UpdatedAt = uuid.Must(uuid.NewV7()), u.ID, u.CreatedAt, u.UpdatedAt
	r.merchants[m.ID] = *m
	return nil
}

func (r *fakeUserRepo) GetByEmail(_ context.Context, email string) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[email]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &u, nil
}

func (r *fakeUserRepo) GetByID(_ context.Context, id uuid.UUID) (*domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if u.ID == id {
			return &u, nil
		}
	}
	return nil, domain.ErrNotFound
}
