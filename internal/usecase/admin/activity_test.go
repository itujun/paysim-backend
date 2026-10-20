package admin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// fakeReader merekam filter yang diterima repository.
type fakeReader struct {
	txFilter  domain.AdminTransactionFilter
	whFilter  domain.AdminWebhookFilter
	retryErr  error
	retriedAt time.Time
}

func (f *fakeReader) ListTransactions(_ context.Context, fl domain.AdminTransactionFilter) ([]domain.AdminTransaction, error) {
	f.txFilter = fl
	return nil, nil
}

func (f *fakeReader) ListWebhooks(_ context.Context, fl domain.AdminWebhookFilter) ([]domain.AdminWebhook, error) {
	f.whFilter = fl
	return nil, nil
}

func (f *fakeReader) RetryWebhook(_ context.Context, id uuid.UUID, now time.Time) (domain.WebhookLog, error) {
	f.retriedAt = now
	return domain.WebhookLog{ID: id, Status: domain.WebhookRetrying}, f.retryErr
}

type countNotifier struct{ n int }

func (c *countNotifier) Notify() { c.n++ }

func TestListTransactions_Filter(t *testing.T) {
	r := &fakeReader{}
	svc := NewService(Deps{Reader: r})
	wid := uuid.New()
	_, err := svc.ListTransactions(context.Background(), TransactionsInput{
		Types:    []domain.TransactionType{domain.TransactionPaymentIn, domain.TransactionPaymentIn, domain.TransactionTopup},
		WalletID: &wid, Limit: ptr(5),
	})
	if err != nil || len(r.txFilter.Types) != 2 || r.txFilter.Limit != 6 || r.txFilter.WalletID != &wid {
		t.Fatalf("filter = %+v err %v (want tipe di-dedupe, limit+1)", r.txFilter, err)
	}
	from, to := time.Now(), time.Now().Add(-time.Hour)
	for name, in := range map[string]TransactionsInput{
		"tipe asing":       {Types: []domain.TransactionType{"bonus"}},
		"wallet+merchant":  {WalletID: &wid, MerchantID: &wid},
		"rentang terbalik": {From: &from, To: &to},
		"rentang kosong":   {From: &from, To: &from},
		"limit 101":        {Limit: ptr(101)},
	} {
		if _, err := svc.ListTransactions(context.Background(), in); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestListWebhooks_Filter(t *testing.T) {
	r := &fakeReader{}
	svc := NewService(Deps{Reader: r})
	if _, err := svc.ListWebhooks(context.Background(), WebhooksInput{Status: "failed"}); err != nil || r.whFilter.Status == nil || *r.whFilter.Status != domain.WebhookFailed || r.whFilter.Limit != DefaultListLimit+1 {
		t.Fatalf("filter = %+v %v", r.whFilter, err)
	}
	if _, err := svc.ListWebhooks(context.Background(), WebhooksInput{Status: "sent"}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("status asing: %v", err)
	}
}

func TestRetryWebhook(t *testing.T) {
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	r, n := &fakeReader{}, &countNotifier{}
	svc := NewService(Deps{Reader: r, Notifier: n, Now: func() time.Time { return now }})
	if _, err := svc.RetryWebhook(context.Background(), uuid.New()); err != nil || n.n != 1 || !r.retriedAt.Equal(now) {
		t.Fatalf("retry: err %v notify %d at %v", err, n.n, r.retriedAt)
	}
	for _, tc := range []struct{ repo, want error }{
		{domain.ErrNotFound, ErrWebhookNotFound},
		{domain.ErrWebhookNotRetryable, domain.ErrWebhookNotRetryable},
		{errors.New("db mati"), nil},
	} {
		r.retryErr = tc.repo
		_, err := svc.RetryWebhook(context.Background(), uuid.New())
		if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%v → %v", tc.repo, err)
		}
	}
	if n.n != 1 {
		t.Errorf("Notify dipanggil saat gagal: %d", n.n)
	}
	// Tanpa Notifier: tidak panic.
	if _, err := NewService(Deps{Reader: &fakeReader{}}).RetryWebhook(context.Background(), uuid.New()); err != nil {
		t.Error(err)
	}
}
