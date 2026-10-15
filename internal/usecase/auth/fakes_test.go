package auth

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

// fakeHasher: deterministik & instan (Argon2 asli diuji di pkg/password).
// Meniru kontrak semaphore: ctx yang sudah selesai → ctx.Err().
// verified mencatat hash apa saja yang di-Verify (untuk membuktikan dummy hash dipakai).
type fakeHasher struct {
	mu       sync.Mutex
	verified []string
	hashErr  error // jika di-set, Hash gagal
}

func (h *fakeHasher) Hash(ctx context.Context, plain string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.hashErr != nil {
		return "", h.hashErr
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
type fakeTokenIssuer struct {
	exp time.Time
	err error
}

func (f *fakeTokenIssuer) Issue(userID uuid.UUID, role string) (string, time.Time, error) {
	if f.err != nil {
		return "", time.Time{}, f.err
	}
	return "access:" + userID.String() + ":" + role, f.exp, nil
}

// fakeRefreshRepo = repository in-memory asli + hook error pada Create.
type fakeRefreshRepo struct {
	*memory.RefreshTokenRepository
	createErr error
}

func (r *fakeRefreshRepo) Create(ctx context.Context, t *domain.RefreshToken) error {
	if r.createErr != nil {
		return r.createErr
	}
	return r.RefreshTokenRepository.Create(ctx, t)
}

// fakeUserRepo = repository in-memory asli + hook error untuk mensimulasikan kegagalan DB.
type fakeUserRepo struct {
	*memory.UserRepository
	err    error // jika di-set, semua Create gagal dengan error ini
	getErr error // jika di-set, GetByID & GetByEmail gagal (meniru DB blip)
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{UserRepository: memory.NewUserRepository(memory.NewLedger())}
}

func (r *fakeUserRepo) CreateWithWallet(ctx context.Context, u *domain.User) error {
	if r.err != nil {
		return r.err
	}
	return r.UserRepository.CreateWithWallet(ctx, u)
}

func (r *fakeUserRepo) CreateWithMerchant(ctx context.Context, u *domain.User, m *domain.Merchant) error {
	if r.err != nil {
		return r.err
	}
	return r.UserRepository.CreateWithMerchant(ctx, u, m)
}

// GetByID dengan hook getErr. Catatan: rotasi refresh token membaca pemilik langsung
// (setara JOIN di dalam tx), BUKAN lewat GetByID — itulah yang dibuktikan test regresi T1.4.
func (r *fakeUserRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.UserRepository.GetByID(ctx, id)
}

func (r *fakeUserRepo) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.UserRepository.GetByEmail(ctx, email)
}

// mustGet mengambil user via email (untuk dimodifikasi lalu disimpan dengan Update).
func (r *fakeUserRepo) mustGet(t *testing.T, email string) domain.User {
	t.Helper()
	u, err := r.UserRepository.GetByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return *u
}

// tokenByHash mengambil refresh token tersimpan; gagal jika tidak ada.
func tokenByHash(t *testing.T, r *fakeRefreshRepo, hash string) domain.RefreshToken {
	t.Helper()
	tok, ok := r.ByHash(hash)
	if !ok {
		t.Fatalf("refresh token %s tidak tersimpan", hash)
	}
	return tok
}
