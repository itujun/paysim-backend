package keyset

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestCursor_RoundTrip(t *testing.T) {
	want := domain.Cursor{CreatedAt: time.Date(2026, 10, 1, 7, 0, 0, 123456000, time.FixedZone("WIB", 7*3600)), ID: uuid.Must(uuid.NewV7())}
	got, err := Decode(Encode(want))
	if err != nil || !got.CreatedAt.Equal(want.CreatedAt) || got.ID != want.ID {
		t.Fatalf("round trip = %+v, %v; want %+v", got, err, want)
	}
}

func TestDecode_Rejects(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, s := range map[string]string{
		"bukan base64": "!!!",
		"bukan JSON":   enc("x"),
		"field asing":  enc(`{"at":"2026-10-01T00:00:00Z","id":"01a15321-5808-7802-8ed7-207e694fcc7b","x":1}`),
		"sisa data":    enc(`{"at":"2026-10-01T00:00:00Z","id":"01a15321-5808-7802-8ed7-207e694fcc7b"}{}`),
		"waktu nol":    enc(`{"at":"0001-01-01T00:00:00Z","id":"01a15321-5808-7802-8ed7-207e694fcc7b"}`),
		"id nol":       enc(`{"at":"2026-10-01T00:00:00Z","id":"00000000-0000-0000-0000-000000000000"}`),
	} {
		if _, err := Decode(s); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestPage(t *testing.T) {
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rows := []domain.Cursor{{CreatedAt: at, ID: uuid.New()}, {CreatedAt: at.Add(-1), ID: uuid.New()}, {CreatedAt: at.Add(-2), ID: uuid.New()}}
	id := func(c domain.Cursor) domain.Cursor { return c }

	page, next := Page(rows, 2, id) // diambil limit+1 → ada halaman berikutnya
	if len(page) != 2 || next == "" {
		t.Fatalf("page %d, next %q", len(page), next)
	}
	if c, _ := Decode(next); c.ID != rows[1].ID {
		t.Errorf("cursor = item terakhir halaman ini; dapat %v", c.ID)
	}
	if page, next := Page(rows[:2], 2, id); len(page) != 2 || next != "" {
		t.Errorf("halaman terakhir: %d %q", len(page), next)
	}
	if page, next := Page([]domain.Cursor{}, 2, id); len(page) != 0 || next != "" {
		t.Errorf("kosong: %d %q", len(page), next)
	}
}

func TestParsePage(t *testing.T) {
	ptr := func(n int) *int { return &n }
	if n, c, err := ParsePage(nil, "  ", 20, 100); err != nil || n != 20 || c != nil {
		t.Fatalf("default: %d %v %v", n, c, err)
	}
	want := domain.Cursor{CreatedAt: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), ID: uuid.Must(uuid.NewV7())}
	n, c, err := ParsePage(ptr(100), Encode(want), 20, 100)
	if err != nil || n != 100 || c == nil || !c.CreatedAt.Equal(want.CreatedAt) || c.ID != want.ID {
		t.Fatalf("batas atas + cursor: %d %v %v", n, c, err)
	}
	for name, tc := range map[string]struct {
		limit  *int
		cursor string
		field  string
	}{
		"limit 0": {ptr(0), "", "limit"}, "limit 101": {ptr(101), "", "limit"}, "cursor rusak": {nil, "!!", "cursor"},
	} {
		var ve *domain.ValidationError
		if _, _, err := ParsePage(tc.limit, tc.cursor, 20, 100); !errors.As(err, &ve) || ve.Field != tc.field {
			t.Errorf("%s: %v", name, err)
		}
	}
}
