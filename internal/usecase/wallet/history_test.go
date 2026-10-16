package wallet

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

type historyEnv struct {
	ledger *memory.Ledger
	svc    *Service
}

func newHistoryEnv() *historyEnv {
	l := memory.NewLedger()
	return &historyEnv{ledger: l, svc: NewService(Deps{Wallets: l, Transactions: l, Tx: l, Topups: l.Topups()})}
}

// activity mengisi ledger lewat usecase asli: a dan b saling transfer + top-up simulasi.
// Mengembalikan a, b. Entri a: 1 top-up + 3 transfer_out + 2 transfer_in = 6.
func (e *historyEnv) activity(t *testing.T) (domain.Wallet, domain.Wallet) {
	t.Helper()
	ctx := context.Background()
	a := e.ledger.AddWallet(uuid.Must(uuid.NewV7()), 0)
	b := e.ledger.AddWallet(uuid.Must(uuid.NewV7()), 100_000_00)
	if _, err := e.svc.SimulateTopup(ctx, SimulateTopupInput{UserID: a.UserID, Amount: 50_000_00, ReferenceID: uuid.Must(uuid.NewV7())}); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := e.svc.Transfer(ctx, TransferInput{FromUserID: a.UserID, ToWalletID: b.ID, Amount: domain.Money(i+1) * 1_000_00, ReferenceID: uuid.Must(uuid.NewV7())}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := e.svc.Transfer(ctx, TransferInput{FromUserID: b.UserID, ToWalletID: a.ID, Amount: 500_00, ReferenceID: uuid.Must(uuid.NewV7())}); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

// walk mengikuti next_cursor sampai habis; gagal bila halaman tak berujung.
func (e *historyEnv) walk(t *testing.T, in HistoryInput) []domain.WalletTransaction {
	t.Helper()
	var all []domain.WalletTransaction
	for range 100 {
		res, err := e.svc.ListTransactions(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, res.Items...)
		if res.NextCursor == "" {
			return all
		}
		if in.Limit != nil && len(res.Items) != *in.Limit {
			t.Fatalf("halaman tidak penuh (%d) tetapi next_cursor terisi", len(res.Items))
		}
		in.Cursor = res.NextCursor
	}
	t.Fatal("pagination tidak berujung")
	return nil
}

func ids(items []domain.WalletTransaction) []uuid.UUID {
	out := make([]uuid.UUID, len(items))
	for i, t := range items {
		out[i] = t.ID
	}
	return out
}

// newestFirst: urutan yang diharapkan dari entri ledger (sumber kebenaran: EntriesOf).
func newestFirst(entries []domain.Transaction) []uuid.UUID {
	entries = slices.Clone(entries)
	slices.SortFunc(entries, func(x, y domain.Transaction) int {
		if c := y.CreatedAt.Compare(x.CreatedAt); c != 0 {
			return c
		}
		return slices.Compare(y.ID[:], x.ID[:])
	})
	out := make([]uuid.UUID, len(entries))
	for i, t := range entries {
		out[i] = t.ID
	}
	return out
}

func TestListTransactions_PaginationCoversAllOnce(t *testing.T) {
	e := newHistoryEnv()
	a, _ := e.activity(t)
	want := newestFirst(e.ledger.EntriesOf(a.ID))
	if len(want) != 6 {
		t.Fatalf("setup: %d entri", len(want))
	}
	for _, limit := range []int{1, 2, 4, 6, 100} {
		got := ids(e.walk(t, HistoryInput{UserID: a.UserID, Limit: &limit}))
		if !slices.Equal(got, want) {
			t.Errorf("limit %d: urutan %v; want %v", limit, got, want)
		}
	}
	// Default limit: semua muat di satu halaman, tanpa cursor.
	res, err := e.svc.ListTransactions(context.Background(), HistoryInput{UserID: a.UserID})
	if err != nil || len(res.Items) != 6 || res.NextCursor != "" {
		t.Errorf("default: %d item, cursor %q, err %v", len(res.Items), res.NextCursor, err)
	}
}

// created_at kembar (resolusi mikrodetik, satu tx menulis banyak baris) → id memecah seri;
// tanpa id di keyset, baris ber-created_at sama akan terlewat/terulang antar halaman.
func TestListTransactions_TieBreakByID(t *testing.T) {
	e := newHistoryEnv()
	a, _ := e.activity(t)
	same := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for _, en := range e.ledger.EntriesOf(a.ID) {
		e.ledger.SetCreatedAt(en.ID, same)
	}
	want := newestFirst(e.ledger.EntriesOf(a.ID))
	one := 1
	if got := ids(e.walk(t, HistoryInput{UserID: a.UserID, Limit: &one})); !slices.Equal(got, want) {
		t.Errorf("urutan %v; want %v (id DESC)", got, want)
	}
}

func TestListTransactions_Counterparty(t *testing.T) {
	e := newHistoryEnv()
	a, b := e.activity(t)
	for _, w := range []struct{ self, other domain.Wallet }{{a, b}, {b, a}} {
		items := e.walk(t, HistoryInput{UserID: w.self.UserID})
		for _, it := range items {
			isTransfer := it.Type == domain.TransactionTransferIn || it.Type == domain.TransactionTransferOut
			switch {
			case isTransfer && (it.CounterpartyWalletID == nil || *it.CounterpartyWalletID != w.other.ID):
				t.Errorf("%s: counterparty = %v; want %s", it.Type, it.CounterpartyWalletID, w.other.ID)
			case !isTransfer && it.CounterpartyWalletID != nil:
				t.Errorf("%s: counterparty = %v; want nil", it.Type, it.CounterpartyWalletID)
			}
		}
	}
}

// Riwayat hanya milik wallet pemilik token: entri wallet lain tidak pernah ikut.
func TestListTransactions_OnlyOwnWallet(t *testing.T) {
	e := newHistoryEnv()
	a, b := e.activity(t)
	for _, it := range e.walk(t, HistoryInput{UserID: b.UserID}) {
		if *it.WalletID != b.ID {
			t.Fatalf("entri wallet %s muncul di riwayat %s", *it.WalletID, b.ID)
		}
	}
	if n := len(e.walk(t, HistoryInput{UserID: a.UserID})); n != 6 {
		t.Errorf("riwayat a = %d entri", n)
	}
}

func TestListTransactions_TypeFilter(t *testing.T) {
	e := newHistoryEnv()
	a, _ := e.activity(t)
	count := func(types ...domain.TransactionType) int {
		items := e.walk(t, HistoryInput{UserID: a.UserID, Types: types})
		for _, it := range items {
			if !slices.Contains(types, it.Type) {
				t.Errorf("filter %v meloloskan %s", types, it.Type)
			}
		}
		return len(items)
	}
	if n := count(domain.TransactionTransferOut); n != 3 {
		t.Errorf("transfer_out = %d; want 3", n)
	}
	if n := count(domain.TransactionTransferIn, domain.TransactionTopupSimulated, domain.TransactionTransferIn); n != 3 {
		t.Errorf("transfer_in+topup_simulated (dengan duplikat) = %d; want 3", n)
	}
	if n := count(domain.TransactionTopup); n != 0 {
		t.Errorf("topup = %d; want 0", n)
	}
}

func TestListTransactions_TimeRange(t *testing.T) {
	e := newHistoryEnv()
	a, _ := e.activity(t)
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	entries := e.ledger.EntriesOf(a.ID)
	for i, en := range entries { // jam ke-0..5
		e.ledger.SetCreatedAt(en.ID, base.Add(time.Duration(i)*time.Hour))
	}
	wib := time.FixedZone("WIB", 7*3600)
	from := base.Add(1 * time.Hour).In(wib) // offset berbeda, instan sama
	to := base.Add(4 * time.Hour)
	got := e.walk(t, HistoryInput{UserID: a.UserID, From: &from, To: &to})
	want := []uuid.UUID{entries[3].ID, entries[2].ID, entries[1].ID} // [jam 1, jam 4)
	if !slices.Equal(ids(got), want) {
		t.Errorf("rentang = %v; want %v", ids(got), want)
	}
}

func TestListTransactions_Validation(t *testing.T) {
	e := newHistoryEnv()
	a, _ := e.activity(t)
	now := time.Now()
	later := now.Add(time.Hour)
	b64 := base64.RawURLEncoding.EncodeToString
	for name, in := range map[string]HistoryInput{
		"limit 0":             {Limit: new(0)},
		"limit negatif":       {Limit: new(-1)},
		"limit > maks":        {Limit: new(MaxHistoryLimit + 1)},
		"tipe tidak dikenal":  {Types: []domain.TransactionType{"bonus"}},
		"tipe kosong":         {Types: []domain.TransactionType{""}},
		"tipe milik merchant": {Types: []domain.TransactionType{domain.TransactionPaymentIn}},
		"from = to":           {From: &now, To: &now},
		"from > to":           {From: &later, To: &now},
		"cursor bukan base64": {Cursor: "!!!"},
		"cursor bukan JSON":   {Cursor: b64([]byte("halo"))},
		"cursor field asing":  {Cursor: b64([]byte(`{"at":"2026-10-01T00:00:00Z","id":"` + uuid.NewString() + `","x":1}`))},
		"cursor tanpa id":     {Cursor: b64([]byte(`{"at":"2026-10-01T00:00:00Z"}`))},
		"cursor tanpa waktu":  {Cursor: b64([]byte(`{"id":"` + uuid.NewString() + `"}`))},
		"cursor base64 std":   {Cursor: base64.StdEncoding.EncodeToString([]byte(`{"at":"2026-10-01T00:00:00Z","id":"` + uuid.NewString() + `"}`))},
		"cursor sampah ekor":  {Cursor: b64([]byte(`{"at":"2026-10-01T00:00:00Z","id":"` + uuid.NewString() + `"}{}`))},
	} {
		t.Run(name, func(t *testing.T) {
			in.UserID = a.UserID
			_, err := e.svc.ListTransactions(context.Background(), in)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v; want ErrValidation", err)
			}
		})
	}
	// Batas atas sah.
	if _, err := e.svc.ListTransactions(context.Background(), HistoryInput{UserID: a.UserID, Limit: new(MaxHistoryLimit)}); err != nil {
		t.Errorf("limit = maks: %v", err)
	}
}

func TestListTransactions_MissingWalletIsInternal(t *testing.T) {
	e := newHistoryEnv()
	_, err := e.svc.ListTransactions(context.Background(), HistoryInput{UserID: uuid.Must(uuid.NewV7())})
	if !errors.Is(err, ErrWalletMissing) {
		t.Fatalf("err = %v; want ErrWalletMissing", err)
	}
}

func TestCursor_RoundTrip(t *testing.T) {
	want := domain.TransactionCursor{CreatedAt: time.Date(2026, 10, 1, 7, 0, 0, 123456000, time.FixedZone("WIB", 7*3600)), ID: uuid.Must(uuid.NewV7())}
	got, err := decodeCursor(encodeCursor(want))
	if err != nil || !got.CreatedAt.Equal(want.CreatedAt) || got.ID != want.ID {
		t.Fatalf("round trip = %+v, %v; want %+v", got, err, want)
	}
}
