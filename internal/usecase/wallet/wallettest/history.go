package wallettest

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/repotest"
	"github.com/itujun/paysim-backend/internal/usecase/wallet"
)

// RunHistorySuite menguji riwayat (ListTransactions) di atas repository asli: urutan terbaru-dulu
// setelah credit serentak (created_at = urutan lock, T1.17) dan keyset pagination saat created_at
// kembar (id sebagai pemecah seri).
func RunHistorySuite(t *testing.T, factory func(t *testing.T) repotest.WalletFixture) {
	// walk membaca seluruh riwayat per halaman `limit` sampai next_cursor kosong.
	walk := func(t *testing.T, svc *wallet.Service, w domain.Wallet, limit int) []domain.WalletTransaction {
		t.Helper()
		var all []domain.WalletTransaction
		cursor := ""
		for page := 0; ; page++ {
			if page > 1000 {
				t.Fatal("pagination tidak berhenti — cursor tidak maju")
			}
			res, err := svc.ListTransactions(context.Background(), wallet.HistoryInput{UserID: w.UserID, Limit: &limit, Cursor: cursor})
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, res.Items...)
			if res.NextCursor == "" {
				return all
			}
			cursor = res.NextCursor
		}
	}
	assertUnique := func(t *testing.T, items []domain.WalletTransaction) {
		t.Helper()
		seen := map[uuid.UUID]bool{}
		for _, it := range items {
			if seen[it.ID] {
				t.Fatalf("entri %s muncul dua kali", it.ID)
			}
			seen[it.ID] = true
		}
	}

	// Credit serentak lalu riwayat dibaca per halaman: balance_after wajib turun tepat satu
	// nominal per baris (terbaru dulu). Dengan created_at = now() (waktu mulai tx), tx yang mulai
	// lebih dulu tapi mendapat lock belakangan tercatat lebih awal → deret terbalik.
	t.Run("riwayat setelah credit serentak: terbaru dulu, balance_after menurun per nominal", func(t *testing.T) {
		const n, amount, limit = 30, domain.Money(10_000_00), 7
		f := factory(t)
		w := f.SeedWallet(t, 0)
		svc := newService(f)
		for i, err := range runParallel(t, f, n, func(ctx context.Context, _ int) error {
			_, err := svc.SimulateTopup(ctx, wallet.SimulateTopupInput{UserID: w.UserID, Amount: amount, ReferenceID: uuid.Must(uuid.NewV7())})
			return err
		}) {
			if err != nil {
				t.Fatalf("top-up #%d: %v", i, err)
			}
		}
		items := walk(t, svc, w, limit)
		if len(items) != n {
			t.Fatalf("riwayat = %d entri; want %d", len(items), n)
		}
		assertUnique(t, items)
		for i, it := range items {
			if want := domain.Money(n-i) * amount; it.BalanceAfter != want {
				t.Fatalf("baris #%d balance_after = %s; want %s (riwayat harus mengikuti urutan credit)", i, it.BalanceAfter, want)
			}
		}
	})

	// created_at semua entri disamakan: keyset (created_at, id) tetap melewati setiap entri
	// tepat sekali, urut id DESC, dengan halaman 1 baris (setiap batas halaman jatuh di seri).
	// Filter dievaluasi di SQL (Postgres) — memory saja tidak membuktikan array tipe, batas waktu
	// from inklusif / to eksklusif, dan lawan transaksi dari baris pasangan.
	t.Run("filter type (OR), from inklusif, to eksklusif, lawan transaksi", func(t *testing.T) {
		ctx := context.Background()
		f := factory(t)
		a, b := f.SeedWallet(t, 100_000_00), f.SeedWallet(t, 100_000_00)
		svc := newService(f)
		if _, err := svc.SimulateTopup(ctx, wallet.SimulateTopupInput{UserID: a.UserID, Amount: 10_000_00, ReferenceID: uuid.Must(uuid.NewV7())}); err != nil {
			t.Fatal(err)
		}
		for _, tr := range []wallet.TransferInput{
			{FromUserID: a.UserID, ToWalletID: b.ID, Amount: 1_00, ReferenceID: uuid.Must(uuid.NewV7())},
			{FromUserID: b.UserID, ToWalletID: a.ID, Amount: 2_00, ReferenceID: uuid.Must(uuid.NewV7())},
		} {
			if _, err := svc.Transfer(ctx, tr); err != nil {
				t.Fatal(err)
			}
		}
		// Entri A: topup_simulated @t0, transfer_out @t1, transfer_in @t2.
		t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
		at := map[domain.TransactionType]time.Time{
			domain.TransactionTopupSimulated: t0, domain.TransactionTransferOut: t0.Add(time.Hour), domain.TransactionTransferIn: t0.Add(2 * time.Hour),
		}
		for _, e := range f.LedgerOf(t, a.ID) {
			f.SetCreatedAt(t, e.ID, at[e.Type])
		}

		list := func(in wallet.HistoryInput) []domain.WalletTransaction {
			t.Helper()
			in.UserID = a.UserID
			res, err := svc.ListTransactions(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			return res.Items
		}
		types := func(items []domain.WalletTransaction) []domain.TransactionType {
			out := make([]domain.TransactionType, len(items))
			for i, it := range items {
				out[i] = it.Type
			}
			return out
		}
		ptr := func(tm time.Time) *time.Time { return &tm }

		out := list(wallet.HistoryInput{Types: []domain.TransactionType{domain.TransactionTransferOut}})
		if len(out) != 1 || out[0].Type != domain.TransactionTransferOut || out[0].Amount != 1_00 ||
			out[0].CounterpartyWalletID == nil || *out[0].CounterpartyWalletID != b.ID {
			t.Errorf("type=transfer_out → %+v; want 1 entri, lawan = wallet B", out)
		}
		if got := types(list(wallet.HistoryInput{Types: []domain.TransactionType{domain.TransactionTransferIn, domain.TransactionTopupSimulated}})); len(got) != 2 ||
			got[0] != domain.TransactionTransferIn || got[1] != domain.TransactionTopupSimulated {
			t.Errorf("type=transfer_in,topup_simulated → %v; want [transfer_in topup_simulated]", got)
		}
		if got := list(wallet.HistoryInput{Types: []domain.TransactionType{domain.TransactionTopup}}); len(got) != 0 {
			t.Errorf("type=topup → %v; want kosong", types(got))
		}
		if got := list(wallet.HistoryInput{}); len(got) != 3 || got[2].CounterpartyWalletID != nil {
			t.Errorf("tanpa filter → %v; want 3 entri, top-up tanpa lawan", types(got))
		}
		// [t1, t2): t1 ikut (inklusif), t2 tidak (eksklusif).
		if got := types(list(wallet.HistoryInput{From: ptr(t0.Add(time.Hour)), To: ptr(t0.Add(2 * time.Hour))})); len(got) != 1 || got[0] != domain.TransactionTransferOut {
			t.Errorf("from=t1 to=t2 → %v; want [transfer_out]", got)
		}
	})

	t.Run("created_at kembar: pagination lengkap, urut id menurun", func(t *testing.T) {
		const n = 6
		f := factory(t)
		w := f.SeedWallet(t, 0)
		svc := newService(f)
		for range n {
			if _, err := svc.SimulateTopup(context.Background(), wallet.SimulateTopupInput{UserID: w.UserID, Amount: 10_000_00, ReferenceID: uuid.Must(uuid.NewV7())}); err != nil {
				t.Fatal(err)
			}
		}
		same := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
		for _, e := range f.LedgerOf(t, w.ID) {
			f.SetCreatedAt(t, e.ID, same)
		}
		items := walk(t, svc, w, 1)
		if len(items) != n {
			t.Fatalf("riwayat = %d entri; want %d", len(items), n)
		}
		assertUnique(t, items)
		for i := 1; i < len(items); i++ {
			if bytes.Compare(items[i-1].ID[:], items[i].ID[:]) <= 0 {
				t.Fatalf("baris #%d tidak urut id menurun: %s lalu %s", i, items[i-1].ID, items[i].ID)
			}
		}
	})
}
