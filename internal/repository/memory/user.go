package memory

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// UserRepository menyimpan users. Wallet & merchant TIDAK disimpan di sini, melainkan di
// Ledger bersama — wallet/merchant hasil register adalah baris yang sama yang dibaca reader
// dan dimutasi WithinTx (setara tabel wallets/merchants tunggal di Postgres).
//
// Urutan lock: UserRepository.mu → Ledger.mu, tidak pernah sebaliknya (Ledger tidak
// mengakses users), jadi keduanya tidak bisa deadlock.
type UserRepository struct {
	mu     sync.Mutex
	users  map[uuid.UUID]domain.User
	ledger *Ledger
	// onDeactivate: dipasang RefreshTokenRepository — SetActive(false) mencabut semua sesi user.
	onDeactivate []func(userID uuid.UUID)
}

var _ domain.UserRepository = (*UserRepository)(nil)

// NewUserRepository memakai ledger sebagai tempat wallet dibuat (wajib non-nil).
func NewUserRepository(ledger *Ledger) *UserRepository {
	if ledger == nil {
		panic("memory.NewUserRepository: ledger nil")
	}
	return &UserRepository{
		users:  map[uuid.UUID]domain.User{},
		ledger: ledger,
	}
}

// CreateWithWallet atomik seperti di Postgres: r.mu dipegang sampai wallet ada di Ledger,
// sehingga tidak ada pengamat yang melihat user tanpa wallet. Email duplikat → tanpa wallet.
func (r *UserRepository) CreateWithWallet(_ context.Context, u *domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insert(u); err != nil {
		return err
	}
	r.ledger.AddWallet(u.ID, 0)
	return nil
}

func (r *UserRepository) CreateWithMerchant(_ context.Context, u *domain.User, m *domain.Merchant) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.insert(u); err != nil {
		return err
	}
	m.ID, m.UserID, m.CreatedAt, m.UpdatedAt = uuid.Must(uuid.NewV7()), u.ID, u.CreatedAt, u.UpdatedAt
	r.ledger.addMerchant(*m)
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
// is_active ikut tercermin di Wallet.OwnerActive (setara JOIN users di query wallet Postgres).
func (r *UserRepository) Update(u domain.User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.users[u.ID] = u
	r.ledger.SetOwnerActive(u.ID, u.IsActive)
}

// Ledger mengembalikan store wallet yang dipakai CreateWithWallet.
func (r *UserRepository) Ledger() *Ledger { return r.ledger }

func (r *UserRepository) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.users)
}

func (r *UserRepository) MerchantOf(userID uuid.UUID) (domain.Merchant, bool) {
	m, err := r.ledger.Merchants().GetByUserID(context.Background(), userID)
	return m, err == nil
}

// owner dipakai RefreshTokenRepository untuk meniru JOIN users di dalam transaksi rotasi.
func (r *UserRepository) owner(id uuid.UUID) (domain.User, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	return u, ok
}
