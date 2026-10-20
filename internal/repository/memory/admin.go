package memory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// AdminReader di UserRepository: butuh email pemilik (users) + ledger (setara JOIN di Postgres).
var _ domain.AdminReader = (*UserRepository)(nil)

func newestFirst[T any](items []T, key func(T) (time.Time, uuid.UUID), after *domain.Cursor, limit int) []T {
	if after != nil {
		items = slices.DeleteFunc(items, func(v T) bool {
			at, id := key(v)
			return compareKey(at, id, after.CreatedAt, after.ID) >= 0
		})
	}
	slices.SortFunc(items, func(a, b T) int {
		at1, id1 := key(a)
		at2, id2 := key(b)
		return -compareKey(at1, id1, at2, id2)
	})
	return items[:min(limit, len(items))]
}

func (r *UserRepository) emails() map[uuid.UUID]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[uuid.UUID]string, len(r.users))
	for id, u := range r.users {
		out[id] = u.Email
	}
	return out
}

func (r *UserRepository) ListTransactions(ctx context.Context, f domain.AdminTransactionFilter) ([]domain.AdminTransaction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		return nil, fmt.Errorf("memory: admin transactions: limit %d tidak valid", f.Limit)
	}
	emails := r.emails() // users.mu dilepas sebelum ledger.mu (urutan sama dengan SetActive)
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []domain.AdminTransaction
	for _, t := range l.entries {
		switch {
		case len(f.Types) > 0 && !slices.Contains(f.Types, t.Type),
			f.WalletID != nil && (t.WalletID == nil || *t.WalletID != *f.WalletID),
			f.MerchantID != nil && (t.MerchantID == nil || *t.MerchantID != *f.MerchantID),
			f.From != nil && t.CreatedAt.Before(*f.From),
			f.To != nil && !t.CreatedAt.Before(*f.To):
			continue
		}
		var owner uuid.UUID
		if t.WalletID != nil {
			owner = l.wallets[*t.WalletID].UserID
		} else if t.MerchantID != nil {
			owner = l.merchants[*t.MerchantID].UserID
		}
		out = append(out, domain.AdminTransaction{Transaction: t, OwnerEmail: emails[owner]})
	}
	return newestFirst(out, func(t domain.AdminTransaction) (time.Time, uuid.UUID) { return t.CreatedAt, t.ID }, f.After, f.Limit), nil
}

func (r *UserRepository) ListWebhooks(ctx context.Context, f domain.AdminWebhookFilter) ([]domain.AdminWebhook, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		return nil, fmt.Errorf("memory: admin webhooks: limit %d tidak valid", f.Limit)
	}
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []domain.AdminWebhook
	for _, w := range l.webhooks {
		if f.Status != nil && w.Status != *f.Status || f.MerchantID != nil && w.MerchantID != *f.MerchantID {
			continue
		}
		w.Payload = nil // query admin tidak mengambil payload
		out = append(out, domain.AdminWebhook{WebhookLog: w, MerchantName: l.merchants[w.MerchantID].BusinessName})
	}
	return newestFirst(out, func(w domain.AdminWebhook) (time.Time, uuid.UUID) { return w.CreatedAt, w.ID }, f.After, f.Limit), nil
}

func (r *UserRepository) RetryWebhook(ctx context.Context, id uuid.UUID, now time.Time) (domain.WebhookLog, error) {
	if err := ctx.Err(); err != nil {
		return domain.WebhookLog{}, err
	}
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.webhooks[id]
	switch {
	case !ok:
		return domain.WebhookLog{}, fmt.Errorf("memory: webhook %s: %w", id, domain.ErrNotFound)
	case w.Status != domain.WebhookFailed:
		return domain.WebhookLog{}, fmt.Errorf("memory: webhook %s: %w", id, domain.ErrWebhookNotRetryable)
	}
	w.Status, w.NextRetryAt = domain.WebhookRetrying, new(now.Truncate(time.Microsecond))
	l.webhooks[id] = w
	w.Payload = nil
	return w, nil
}
