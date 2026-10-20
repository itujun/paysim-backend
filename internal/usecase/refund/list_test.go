package refund

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

// stubRefunds: n refund berurutan waktu (terbaru dulu), menghormati Limit & After.
type stubRefunds struct{ items []domain.RefundListItem }

func (s stubRefunds) ListRefunds(_ context.Context, f domain.RefundFilter) ([]domain.RefundListItem, error) {
	var out []domain.RefundListItem
	for _, x := range s.items {
		if f.After != nil && !x.ProcessedAt.Before(f.After.CreatedAt) {
			continue
		}
		out = append(out, x)
	}
	return out[:min(f.Limit, len(out))], nil
}

func TestQuery_Pagination(t *testing.T) {
	base := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	var r stubRefunds
	for i := range 3 {
		r.items = append(r.items, domain.RefundListItem{Refund: domain.Refund{ID: uuid.New(), ProcessedAt: base.Add(-time.Duration(i) * time.Minute)}})
	}
	two := 2
	p1, err := Query(context.Background(), r, nil, QueryInput{Limit: &two})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("halaman 1: %d next=%q err=%v", len(p1.Items), p1.NextCursor, err)
	}
	p2, err := Query(context.Background(), r, nil, QueryInput{Limit: &two, Cursor: p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != r.items[2].ID || p2.NextCursor != "" {
		t.Fatalf("halaman 2: %+v next=%q err=%v", p2.Items, p2.NextCursor, err)
	}
}
