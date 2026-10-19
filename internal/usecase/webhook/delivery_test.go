package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/repository/memory"
	"github.com/itujun/paysim-backend/pkg/secretbox"
	"github.com/itujun/paysim-backend/pkg/webhooksig"
)

// fakeSender: status per panggilan (antrian), merekam request; aman dipakai serentak.
type fakeSender struct {
	mu        sync.Mutex
	statuses  []int
	err       error
	requests  []sentRequest
	active    atomic.Int32
	maxActive atomic.Int32
	delay     time.Duration
}

type sentRequest struct {
	url     string
	headers map[string]string
	body    []byte
}

func (f *fakeSender) Send(_ context.Context, url string, headers map[string]string, body []byte) (int, error) {
	n := f.active.Add(1)
	for m := f.maxActive.Load(); n > m && !f.maxActive.CompareAndSwap(m, n); m = f.maxActive.Load() {
	}
	time.Sleep(f.delay)
	f.active.Add(-1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, sentRequest{url, headers, bytes.Clone(body)})
	if f.err != nil {
		return 0, f.err
	}
	status := 200
	if len(f.statuses) > 0 {
		status, f.statuses = f.statuses[0], f.statuses[1:]
	}
	return status, nil
}

type deliveryEnv struct {
	l      *memory.Ledger
	box    *secretbox.Box
	sender *fakeSender
	d      *Deliverer
	now    time.Time
	m      domain.Merchant
	secret string
}

var policy = domain.RetryPolicy{MaxAttempts: 5, Base: 30 * time.Second}

func newDeliveryEnv(t *testing.T, withSecret bool) *deliveryEnv {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{5}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	e := &deliveryEnv{l: memory.NewLedger(), box: box, sender: &fakeSender{}, now: time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)}
	u := domain.User{Email: uuid.NewString() + "@mail.com", PasswordHash: "x", Role: domain.RoleMerchant}
	e.m = domain.Merchant{BusinessName: "Toko", APIKeyHash: uuid.NewString(), CallbackURL: "https://toko.test/hook"}
	if withSecret {
		e.secret = "whsec_rahasia"
		e.m.WebhookSecretEnc, _ = box.Seal([]byte(e.secret))
	}
	if err := memory.NewUserRepository(e.l).CreateWithMerchant(context.Background(), &u, &e.m); err != nil {
		t.Fatal(err)
	}
	e.d = NewDeliverer(DeliveryDeps{
		Repo: e.l.Webhooks(), Sender: e.sender, Secrets: box, Policy: policy, Lease: time.Minute,
		Now: func() time.Time { return e.now }, Rand: func() float64 { return 0.5 }, // jitter netral
	})
	return e
}

func (e *deliveryEnv) enqueue(t *testing.T) domain.WebhookLog {
	t.Helper()
	w, err := domain.NewWebhookLog(e.m.ID, nil, domain.WebhookPaymentSucceeded, e.m.CallbackURL, map[string]string{"payment_id": "p1"}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	err = e.l.WithinTx(context.Background(), func(ctx context.Context, r domain.Repos) error {
		if _, err := r.Merchants.LockByID(ctx, e.m.ID); err != nil {
			return err
		}
		return r.Webhooks.Enqueue(ctx, w)
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (e *deliveryEnv) run(t *testing.T) int {
	t.Helper()
	n, err := e.d.DeliverDue(context.Background(), 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *deliveryEnv) get(t *testing.T, id uuid.UUID) domain.WebhookLog {
	t.Helper()
	w, ok := e.l.Webhooks().Get(id)
	if !ok {
		t.Fatal("event hilang")
	}
	return w
}

func TestDeliverDue_SignedDeliveryVerifiableByMerchant(t *testing.T) {
	e := newDeliveryEnv(t, true)
	w := e.enqueue(t)
	if n := e.run(t); n != 1 {
		t.Fatalf("%d event diklaim", n)
	}
	if len(e.sender.requests) != 1 {
		t.Fatalf("%d request", len(e.sender.requests))
	}
	req := e.sender.requests[0]
	if req.url != e.m.CallbackURL || !bytes.Equal(req.body, w.Payload) ||
		req.headers[HeaderEventID] != w.ID.String() || req.headers[HeaderEventType] != "payment.succeeded" {
		t.Errorf("request = %+v", req)
	}
	// Merchant memverifikasi dengan secret plaintext yang ia terima saat register/rotate.
	if err := webhooksig.Verify([]byte(e.secret), req.headers[webhooksig.Header], req.body, e.now, webhooksig.DefaultTolerance); err != nil {
		t.Fatalf("signature tidak bisa diverifikasi merchant: %v", err)
	}
	got := e.get(t, w.ID)
	if got.Status != domain.WebhookDelivered || got.AttemptCount != 1 || got.DeliveredAt == nil ||
		got.ResponseStatusCode == nil || *got.ResponseStatusCode != 200 || got.NextRetryAt != nil {
		t.Errorf("status tersimpan = %+v", got)
	}
	if e.run(t) != 0 || len(e.sender.requests) != 1 {
		t.Error("event delivered dikirim lagi")
	}
}

func TestDeliverDue_BackoffThenFailedAfterMaxAttempts(t *testing.T) {
	e := newDeliveryEnv(t, true)
	e.sender.statuses = []int{500, 503, 404, 500, 502}
	w := e.enqueue(t)
	wantDelays := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute}
	for i, delay := range wantDelays {
		e.run(t)
		got := e.get(t, w.ID)
		if got.Status != domain.WebhookRetrying || got.AttemptCount != i+1 || !got.NextRetryAt.Equal(e.now.Add(delay)) {
			t.Fatalf("percobaan %d: %s attempt %d next %v; want retrying, jadwal +%v", i+1, got.Status, got.AttemptCount, got.NextRetryAt, delay)
		}
		if e.run(t) != 0 {
			t.Fatalf("percobaan %d: dikirim ulang sebelum jadwal backoff", i+1)
		}
		e.now = *got.NextRetryAt
	}
	e.run(t)
	got := e.get(t, w.ID)
	if got.Status != domain.WebhookFailed || got.AttemptCount != 5 || got.NextRetryAt != nil ||
		got.LastError == nil || *got.LastError != "merchant membalas HTTP 502" {
		t.Fatalf("setelah 5 percobaan: %+v", got)
	}
	if len(e.sender.requests) != 5 {
		t.Errorf("%d request; want 5", len(e.sender.requests))
	}
	e.now = e.now.Add(24 * time.Hour)
	if e.run(t) != 0 {
		t.Error("event failed diklaim lagi")
	}
}

func TestDeliverDue_ConnectionErrorRetries_TargetInvalidFailsPermanently(t *testing.T) {
	e := newDeliveryEnv(t, true)
	e.sender.err = errors.New("connection refused")
	w := e.enqueue(t)
	e.run(t)
	if got := e.get(t, w.ID); got.Status != domain.WebhookRetrying || got.ResponseStatusCode != nil || *got.LastError != "connection refused" {
		t.Fatalf("error koneksi: %+v", got)
	}

	e2 := newDeliveryEnv(t, true)
	e2.sender.err = fmt.Errorf("%w: diblokir", domain.ErrWebhookTargetInvalid)
	w2 := e2.enqueue(t)
	e2.run(t)
	if got := e2.get(t, w2.ID); got.Status != domain.WebhookFailed || got.AttemptCount != 1 {
		t.Fatalf("target diblokir: %+v; want failed tanpa retry", got)
	}
}

func TestDeliverDue_MerchantWithoutSecretNeverSentUnsigned(t *testing.T) {
	e := newDeliveryEnv(t, false)
	w := e.enqueue(t)
	e.run(t)
	if len(e.sender.requests) != 0 {
		t.Fatal("webhook terkirim tanpa tanda tangan")
	}
	got := e.get(t, w.ID)
	// Alasan harus tepat (admin menindaklanjuti dengan rotate secret, bukan memeriksa kunci server).
	if got.Status != domain.WebhookFailed || got.LastError == nil || !strings.Contains(*got.LastError, "belum punya webhook secret") {
		t.Fatalf("status = %+v; want failed dengan alasan secret belum ada", got)
	}

	// Kunci enkripsi berganti: secret tidak terbuka → failed, bukan dikirim/ditandatangani asal.
	e2 := newDeliveryEnv(t, true)
	other, _ := secretbox.New(bytes.Repeat([]byte{6}, secretbox.KeySize))
	e2.d.d.Secrets = other
	w2 := e2.enqueue(t)
	e2.run(t)
	if got := e2.get(t, w2.ID); len(e2.sender.requests) != 0 || got.Status != domain.WebhookFailed || !strings.Contains(*got.LastError, "tidak bisa dibuka") {
		t.Fatalf("secret tak terbuka: %+v", got)
	}
}

func TestDeliverDue_ConcurrencyBound(t *testing.T) {
	e := newDeliveryEnv(t, true)
	e.sender.delay = 20 * time.Millisecond
	for range 9 {
		e.enqueue(t)
	}
	if n, err := e.d.DeliverDue(context.Background(), 9, 3); err != nil || n != 9 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if m := e.sender.maxActive.Load(); m != 3 {
		t.Errorf("pengiriman serentak maksimum %d; want 3", m)
	}
	if _, err := e.d.DeliverDue(context.Background(), 0, 3); err == nil {
		t.Error("limit 0 diterima")
	}
}

// Percobaan yang lease-nya habis (worker lambat) tidak menimpa hasil percobaan yang lebih baru.
func TestDeliverDue_StaleAttemptDoesNotOverwrite(t *testing.T) {
	e := newDeliveryEnv(t, true)
	w := e.enqueue(t)
	claimed, _ := e.l.Webhooks().ClaimDue(context.Background(), e.now, time.Minute, 10) // worker A
	e.now = e.now.Add(time.Minute)                                                      // lease A habis
	e.run(t)                                                                            // worker B: delivered
	stale := claimed[0]
	if err := e.d.deliver(context.Background(), stale); err != nil {
		t.Fatalf("lease hilang harus diabaikan, bukan error: %v", err)
	}
	if got := e.get(t, w.ID); got.Status != domain.WebhookDelivered || got.AttemptCount != 2 {
		t.Fatalf("hasil percobaan basi menimpa: %+v", got)
	}
}
