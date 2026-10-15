package wallet

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
)

// fakeGateway mencatat permintaan dan mengembalikan hasil yang diatur test.
type fakeGateway struct {
	calls []domain.GatewayPaymentRequest
	err   error
	// onCall dijalankan sebelum return (mis. membatalkan ctx request untuk meniru client pergi).
	onCall func()

	// ParseNotification: mengembalikan notif/parseErr apa adanya (verifikasi signature asli
	// diuji di external/midtrans).
	notif    domain.TopupNotification
	parseErr error
}

func (g *fakeGateway) ParseNotification([]byte) (domain.TopupNotification, error) {
	return g.notif, g.parseErr
}

func (g *fakeGateway) CreatePayment(_ context.Context, req domain.GatewayPaymentRequest) (domain.GatewayPayment, error) {
	g.calls = append(g.calls, req)
	if g.onCall != nil {
		g.onCall()
	}
	if g.err != nil {
		return domain.GatewayPayment{}, g.err
	}
	return domain.GatewayPayment{Token: "tok-" + req.OrderID, RedirectURL: "https://pay.test/" + req.OrderID}, nil
}

var fixedNow = time.Date(2026, 10, 16, 4, 30, 0, 0, time.UTC)

type topupEnv struct {
	ledger  *memory.Ledger
	gateway *fakeGateway
	svc     *Service
}

func newTopupEnv() *topupEnv {
	l := memory.NewLedger()
	return newTopupEnvWith(l, l.Topups())
}

func (e *topupEnv) seed() domain.Wallet { return e.ledger.AddWallet(uuid.Must(uuid.NewV7()), 0) }

func TestCreateTopup_Success(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()

	res, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if err != nil {
		t.Fatal(err)
	}
	tp := res.Topup
	if tp.WalletID != w.ID || tp.Amount != 50_000_00 || tp.Status != domain.TopupPending || tp.OrderID != tp.ID.String() {
		t.Errorf("topup = %+v", tp)
	}
	if tp.SnapToken == nil || *tp.SnapToken != "tok-"+tp.OrderID || tp.RedirectURL == nil || *tp.RedirectURL != "https://pay.test/"+tp.OrderID {
		t.Errorf("sesi pembayaran tidak terpasang di hasil: %+v", tp)
	}
	if !res.ExpiresAt.Equal(fixedNow.Add(TopupExpiry)) {
		t.Errorf("ExpiresAt = %v; want now+%v", res.ExpiresAt, TopupExpiry)
	}

	// Gateway menerima order_id, nominal, dan masa berlaku yang sama dengan baris tersimpan.
	if len(e.gateway.calls) != 1 {
		t.Fatalf("gateway dipanggil %d kali; want 1", len(e.gateway.calls))
	}
	want := domain.GatewayPaymentRequest{OrderID: tp.OrderID, Amount: 50_000_00, StartTime: fixedNow, Expiry: 60 * time.Minute}
	if got := e.gateway.calls[0]; got != want {
		t.Errorf("gateway request = %+v; want %+v", got, want)
	}

	stored, ok := e.ledger.Topups().Get(tp.ID)
	if !ok || stored.Status != domain.TopupPending || stored.SnapToken == nil || *stored.SnapToken != *tp.SnapToken || !stored.CreatedAt.Equal(fixedNow) {
		t.Errorf("tersimpan = %+v", stored)
	}
	// Saldo tidak berubah & tidak ada entri ledger: credit hanya lewat webhook terverifikasi.
	if got, _ := e.ledger.GetByUserID(context.Background(), w.UserID); got.Balance != 0 {
		t.Errorf("saldo = %s; want 0 (belum dibayar)", got.Balance)
	}
	if n := len(e.ledger.EntriesOf(w.ID)); n != 0 {
		t.Errorf("entri ledger = %d; want 0", n)
	}
}

func TestCreateTopup_AmountValidation(t *testing.T) {
	for _, tc := range []struct {
		amount domain.Money
		ok     bool
	}{
		{0, false}, {-10_000_00, false},
		{10_000_50, false},                   // ada sen
		{9_999_00, false}, {10_000_00, true}, // batas bawah
		{10_000_000_00, true}, {10_000_001_00, false}, // batas atas
	} {
		t.Run(tc.amount.String(), func(t *testing.T) {
			e := newTopupEnv()
			w := e.seed()
			_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: tc.amount})
			if tc.ok {
				if err != nil {
					t.Fatalf("err = %v; want sukses", err)
				}
				return
			}
			var ve *domain.ValidationError
			if !errors.As(err, &ve) || ve.Field != "amount" {
				t.Fatalf("err = %v; want ValidationError amount", err)
			}
			if len(e.gateway.calls) != 0 || len(e.ledger.Topups().All()) != 0 {
				t.Error("input tidak valid tetap menyimpan top-up / memanggil gateway")
			}
		})
	}
}

func TestCreateTopup_InactiveOwner(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	e.ledger.SetOwnerActive(w.UserID, false)

	_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, domain.ErrAccountInactive) {
		t.Fatalf("err = %v; want ErrAccountInactive", err)
	}
	if len(e.gateway.calls) != 0 || len(e.ledger.Topups().All()) != 0 {
		t.Error("akun nonaktif tetap menyimpan top-up / memanggil gateway")
	}
}

func TestCreateTopup_MissingWalletIsInternal(t *testing.T) {
	e := newTopupEnv()
	_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: uuid.Must(uuid.NewV7()), Amount: 50_000_00})
	if !errors.Is(err, ErrWalletMissing) {
		t.Fatalf("err = %v; want ErrWalletMissing", err)
	}
}

// Gateway gagal → top-up ditandai failed (tidak menggantung pending tanpa sesi), error tetap
// terbaca sebagai kegagalan gateway.
func TestCreateTopup_GatewayFailureMarksFailed(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	e.gateway.err = fmt.Errorf("midtrans: %w: HTTP 503", domain.ErrGatewayUnavailable)

	_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, domain.ErrGatewayUnavailable) {
		t.Fatalf("err = %v; want ErrGatewayUnavailable", err)
	}
	all := e.ledger.Topups().All()
	if len(all) != 1 || all[0].Status != domain.TopupFailed || all[0].SnapToken != nil {
		t.Errorf("topups = %+v; want satu baris failed tanpa sesi", all)
	}
}

// Client pergi saat gateway dipanggil: penandaan failed tetap jalan (ctx terpisah), error ctx
// diteruskan agar handler memetakannya ke 499 — bukan 502.
func TestCreateTopup_ClientGoneStillMarksFailed(t *testing.T) {
	e := newTopupEnv()
	w := e.seed()
	ctx, cancel := context.WithCancel(context.Background())
	e.gateway.onCall = cancel
	e.gateway.err = fmt.Errorf("midtrans: %w", context.Canceled)

	_, err := e.svc.CreateTopup(ctx, TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
	if all := e.ledger.Topups().All(); len(all) != 1 || all[0].Status != domain.TopupFailed {
		t.Errorf("topups = %+v; want failed walau ctx request batal", all)
	}
}

// failingTopups membungkus repo memory dan bisa menggagalkan method tertentu.
type failingTopups struct {
	memory.TopupRepository
	createErr, attachErr, markErr error
}

func (f failingTopups) Create(ctx context.Context, t domain.Topup) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.TopupRepository.Create(ctx, t)
}

func (f failingTopups) AttachPayment(ctx context.Context, id uuid.UUID, p domain.GatewayPayment) error {
	if f.attachErr != nil {
		return f.attachErr
	}
	return f.TopupRepository.AttachPayment(ctx, id, p)
}

func (f failingTopups) MarkFailed(ctx context.Context, id uuid.UUID) error {
	if f.markErr != nil {
		return f.markErr
	}
	return f.TopupRepository.MarkFailed(ctx, id)
}

// Baris topups wajib ada SEBELUM gateway dipanggil: kalau simpan gagal, Midtrans tidak boleh
// punya transaksi yang notifikasinya tidak akan menemukan order_id.
func TestCreateTopup_CreateFailsBeforeGateway(t *testing.T) {
	l := memory.NewLedger()
	dbDown := errors.New("db down")
	e := newTopupEnvWith(l, failingTopups{TopupRepository: l.Topups(), createErr: dbDown})
	w := e.seed()

	_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, dbDown) {
		t.Fatalf("err = %v; want db down", err)
	}
	if len(e.gateway.calls) != 0 {
		t.Error("gateway dipanggil padahal baris topups gagal disimpan")
	}
}

func TestCreateTopup_AttachFailure(t *testing.T) {
	l := memory.NewLedger()
	dbDown := errors.New("db down")
	e := newTopupEnvWith(l, failingTopups{TopupRepository: l.Topups(), attachErr: dbDown})
	w := e.seed()

	res, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, dbDown) || res.Topup.RedirectURL != nil {
		t.Fatalf("res=%+v err=%v; want error tanpa link pembayaran", res, err)
	}
}

func TestCreateTopup_MarkFailedErrorJoined(t *testing.T) {
	l := memory.NewLedger()
	markErr := errors.New("db down saat mark failed")
	e := newTopupEnvWith(l, failingTopups{TopupRepository: l.Topups(), markErr: markErr})
	e.gateway.err = domain.ErrGatewayUnavailable
	w := e.seed()

	_, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: w.UserID, Amount: 50_000_00})
	if !errors.Is(err, domain.ErrGatewayUnavailable) || !errors.Is(err, markErr) {
		t.Fatalf("err = %v; want gabungan gateway + mark failed", err)
	}
}

func newTopupEnvWith(l *memory.Ledger, topups domain.TopupRepository) *topupEnv {
	g := &fakeGateway{}
	return &topupEnv{ledger: l, gateway: g, svc: NewService(Deps{
		Wallets: l, Tx: l, Topups: topups, Gateway: g, Now: func() time.Time { return fixedNow },
	})}
}

func TestGetTopup(t *testing.T) {
	e := newTopupEnv()
	owner := e.seed()
	res, err := e.svc.CreateTopup(context.Background(), TopupInput{UserID: owner.UserID, Amount: 50_000_00})
	if err != nil {
		t.Fatal(err)
	}

	got, err := e.svc.GetTopup(context.Background(), owner.UserID, res.Topup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Topup.ID != res.Topup.ID || got.Topup.Status != domain.TopupPending || !got.ExpiresAt.Equal(fixedNow.Add(TopupExpiry)) {
		t.Errorf("GetTopup = %+v", got)
	}

	// Milik orang lain dan ID yang tidak ada: error yang sama (anti-IDOR).
	other := e.seed()
	for name, tc := range map[string]struct{ user, id uuid.UUID }{
		"milik user lain": {other.UserID, res.Topup.ID},
		"tidak ada":       {owner.UserID, uuid.Must(uuid.NewV7())},
	} {
		if _, err := e.svc.GetTopup(context.Background(), tc.user, tc.id); !errors.Is(err, ErrTopupNotFound) {
			t.Errorf("%s: err = %v; want ErrTopupNotFound", name, err)
		}
	}
}
