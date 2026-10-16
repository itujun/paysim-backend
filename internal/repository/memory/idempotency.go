package memory

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

// IdempotencyStore meniru store Redis (hash + PEXPIRE, skrip Lua atomik) di memori: satu mutex
// = satu skrip Lua. Kedaluwarsa dihitung saat dibaca (setara expiry pasif Redis).
type IdempotencyStore struct {
	mu   sync.Mutex
	now  func() time.Time
	keys map[domain.IdempotencyScope]idemEntry
}

type idemEntry struct {
	token     string
	record    domain.IdempotencyRecord
	expiresAt time.Time
}

var _ domain.IdempotencyStore = (*IdempotencyStore)(nil)

// NewIdempotencyStore: now nil = time.Now.
func NewIdempotencyStore(now func() time.Time) *IdempotencyStore {
	if now == nil {
		now = time.Now
	}
	return &IdempotencyStore{now: now, keys: map[domain.IdempotencyScope]idemEntry{}}
}

// live: pemanggil memegang mu.
func (s *IdempotencyStore) live(sc domain.IdempotencyScope) (idemEntry, bool) {
	e, ok := s.keys[sc]
	if ok && !s.now().Before(e.expiresAt) {
		delete(s.keys, sc)
		return idemEntry{}, false
	}
	return e, ok
}

func (s *IdempotencyStore) Begin(ctx context.Context, sc domain.IdempotencyScope, requestHash string, ttl time.Duration) (string, *domain.IdempotencyRecord, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.live(sc); ok {
		rec := e.record
		rec.Response.Body = slices.Clone(rec.Response.Body)
		return "", &rec, nil
	}
	token := rand.Text()
	s.keys[sc] = idemEntry{
		token:     token,
		record:    domain.IdempotencyRecord{Status: domain.IdempotencyProcessing, RequestHash: requestHash},
		expiresAt: s.now().Add(ttl),
	}
	return token, nil, nil
}

func (s *IdempotencyStore) Complete(ctx context.Context, sc domain.IdempotencyScope, token string, res domain.StoredResponse, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live(sc)
	if !ok || e.token != token {
		return fmt.Errorf("memory: complete idempotency: %w", domain.ErrIdempotencyNotOwner)
	}
	res.Body = slices.Clone(res.Body)
	e.record.Status, e.record.Response, e.expiresAt = domain.IdempotencyCompleted, res, s.now().Add(ttl)
	s.keys[sc] = e
	return nil
}

func (s *IdempotencyStore) Release(ctx context.Context, sc domain.IdempotencyScope, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live(sc)
	if !ok || e.token != token {
		return fmt.Errorf("memory: release idempotency: %w", domain.ErrIdempotencyNotOwner)
	}
	delete(s.keys, sc)
	return nil
}

// Flush (helper test) meniru Redis kehilangan seluruh state (restart tanpa persistence/FLUSHALL).
func (s *IdempotencyStore) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.keys)
}
