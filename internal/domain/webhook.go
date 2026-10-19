package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
)

// WebhookEventType: jenis event webhook keluar. Identik dengan CHECK webhook_logs.event_type.
type WebhookEventType string

const (
	WebhookPaymentSucceeded WebhookEventType = "payment.succeeded"
	WebhookRefundSucceeded  WebhookEventType = "refund.succeeded"
	WebhookRefundFailed     WebhookEventType = "refund.failed"
)

func WebhookEventTypes() []WebhookEventType {
	return []WebhookEventType{WebhookPaymentSucceeded, WebhookRefundFailed, WebhookRefundSucceeded}
}

// WebhookStatus: status pengiriman. Identik dengan CHECK webhook_logs.status.
type WebhookStatus string

const (
	WebhookPending   WebhookStatus = "pending"   // belum pernah dikirim (atau sedang dikirim, lihat lease)
	WebhookDelivered WebhookStatus = "delivered" // merchant membalas 2xx
	WebhookRetrying  WebhookStatus = "retrying"  // gagal, dijadwalkan ulang (NextRetryAt)
	WebhookFailed    WebhookStatus = "failed"    // percobaan habis / tidak bisa dikirim — terlihat di admin (US5.2)
)

func WebhookStatuses() []WebhookStatus {
	return []WebhookStatus{WebhookDelivered, WebhookFailed, WebhookPending, WebhookRetrying}
}

// WebhookLog adalah satu event webhook ke merchant beserta status pengirimannya (outbox):
// di-INSERT di transaksi yang sama dengan perubahan yang memicunya, lalu dikirim worker.
// Pengiriman at-least-once — merchant men-dedupe lewat ID (header PaySim-Event-Id).
type WebhookLog struct {
	ID               uuid.UUID // = id event di payload & header PaySim-Event-Id
	MerchantID       uuid.UUID
	PaymentRequestID *uuid.UUID // invoice terkait (maks. satu event per tipe per invoice)
	EventType        WebhookEventType
	Payload          []byte // JSON envelope; yang ditandatangani = byte yang dikirim
	TargetURL        string
	Status           WebhookStatus
	AttemptCount     int
	// NextRetryAt: kapan boleh diklaim worker (pending/retrying); nil untuk status final.
	NextRetryAt        *time.Time
	LastAttemptedAt    *time.Time
	ResponseStatusCode *int
	LastError          *string
	DeliveredAt        *time.Time
	CreatedAt          time.Time
}

// webhookEnvelope: bentuk payload yang diterima merchant (pola Stripe/Xendit).
type webhookEnvelope struct {
	ID        uuid.UUID        `json:"id"`
	Type      WebhookEventType `json:"type"`
	CreatedAt time.Time        `json:"created_at"`
	Data      any              `json:"data"`
}

// NewWebhookLog membuat event pending yang langsung bisa diklaim (NextRetryAt = now).
func NewWebhookLog(merchantID uuid.UUID, paymentRequestID *uuid.UUID, typ WebhookEventType, targetURL string, data any, now time.Time) (WebhookLog, error) {
	if merchantID == uuid.Nil || targetURL == "" {
		return WebhookLog{}, errors.New("domain: webhook tanpa merchant/target")
	}
	id, err := uuid.NewV7()
	if err != nil {
		return WebhookLog{}, fmt.Errorf("domain: generate webhook id: %w", err)
	}
	now = dbTime(now)
	payload, err := json.Marshal(webhookEnvelope{ID: id, Type: typ, CreatedAt: now.UTC(), Data: data})
	if err != nil {
		return WebhookLog{}, fmt.Errorf("domain: payload webhook: %w", err)
	}
	return WebhookLog{
		ID: id, MerchantID: merchantID, PaymentRequestID: paymentRequestID, EventType: typ, Payload: payload,
		TargetURL: targetURL, Status: WebhookPending, NextRetryAt: &now, CreatedAt: now,
	}, nil
}

// RetryPolicy: jadwal ulang setelah percobaan gagal. Percobaan ke-n (1-based) yang gagal
// dijadwalkan ulang setelah Base·2^(n-1) ± Jitter; percobaan ke-MaxAttempts yang gagal = failed.
type RetryPolicy struct {
	MaxAttempts int
	Base        time.Duration
	Jitter      float64 // proporsi acak ±, mis. 0.2 = ±20% (menyebar retry banyak event serentak)
}

// Delay untuk percobaan berikutnya setelah percobaan ke-attempt gagal (tanpa jitter bila rnd nil).
func (p RetryPolicy) Delay(attempt int, rnd func() float64) time.Duration {
	d := p.Base << min(attempt-1, 20) // batas geser: tidak overflow untuk konfigurasi aneh
	if p.Jitter > 0 && rnd != nil {
		d = time.Duration(float64(d) * (1 + p.Jitter*(2*rnd()-1)))
	}
	return d
}

// DefaultRetryRand: sumber jitter produksi.
func DefaultRetryRand() float64 { return rand.Float64() } //nolint:gosec // jitter jadwal, bukan keamanan

// WebhookAttempt: hasil satu percobaan kirim.
type WebhookAttempt struct {
	StatusCode int    // 0 = tidak ada respons HTTP (timeout, koneksi ditolak, alamat diblokir)
	Err        string // ringkasan error untuk admin (tanpa secret); kosong bila ada respons
	// Permanent: tidak ada gunanya mengulang (mis. merchant belum punya secret, URL tidak valid).
	Permanent bool
}

func (a WebhookAttempt) Succeeded() bool { return a.StatusCode >= 200 && a.StatusCode < 300 }

// maxLastErrorLen: last_error dipotong — respons/error merchant bisa panjang.
const maxLastErrorLen = 500

// Record menerapkan hasil percobaan ke-AttemptCount (sudah dinaikkan saat klaim): 2xx →
// delivered; gagal permanen atau percobaan habis → failed; selain itu retrying + jadwal backoff.
func (w *WebhookLog) Record(a WebhookAttempt, policy RetryPolicy, now time.Time, rnd func() float64) {
	now = dbTime(now)
	w.LastAttemptedAt = &now
	w.ResponseStatusCode, w.LastError = nil, nil
	if a.StatusCode != 0 {
		w.ResponseStatusCode = new(a.StatusCode)
	}
	if e := a.Err; e != "" {
		if len(e) > maxLastErrorLen {
			e = e[:maxLastErrorLen]
		}
		w.LastError = &e
	} else if !a.Succeeded() {
		w.LastError = new(fmt.Sprintf("merchant membalas HTTP %d", a.StatusCode))
	}
	switch {
	case a.Succeeded():
		w.Status, w.NextRetryAt, w.DeliveredAt = WebhookDelivered, nil, &now
	case a.Permanent || w.AttemptCount >= policy.MaxAttempts:
		w.Status, w.NextRetryAt = WebhookFailed, nil
	default:
		next := dbTime(now.Add(policy.Delay(w.AttemptCount, rnd)))
		w.Status, w.NextRetryAt = WebhookRetrying, &next
	}
}

// ClaimedWebhook: event yang sedang dipegang satu worker (lease) + secret merchant terenkripsi.
type ClaimedWebhook struct {
	Log       WebhookLog
	SecretEnc []byte // nil = merchant belum punya secret
}

// ErrWebhookLeaseLost: hasil percobaan tidak disimpan karena event sudah diklaim ulang (lease
// habis — percobaan ini terlalu lama). Percobaan baru yang memegang event yang menentukan.
var ErrWebhookLeaseLost = errors.New("domain: lease webhook sudah berpindah")

// WebhookTxRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx: event outbox
// di-INSERT di tx yang sama dengan perubahan pemicunya (tidak ada event yang hilang bila proses
// mati setelah COMMIT, tidak ada event untuk perubahan yang di-rollback).
type WebhookTxRepository interface {
	Enqueue(ctx context.Context, w WebhookLog) error
}

// WebhookDeliveryRepository: operasi worker pengiriman (di luar tx saldo).
type WebhookDeliveryRepository interface {
	// ClaimDue mengklaim paling banyak limit event pending/retrying yang jatuh tempo (paling lama
	// dulu): AttemptCount+1, LastAttemptedAt = now, NextRetryAt = now+lease (lease = event tidak
	// terlihat worker lain). Baris yang dikunci tx lain dilewati (SKIP LOCKED). Proses mati di
	// tengah kirim → lease habis → event diklaim ulang (at-least-once).
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]ClaimedWebhook, error)
	// SaveResult menyimpan hasil Record — hanya bila event masih pada percobaan yang sama
	// (AttemptCount); selain itu ErrWebhookLeaseLost.
	SaveResult(ctx context.Context, w WebhookLog) error
}

// ErrWebhookTargetInvalid: target tidak akan pernah bisa dikirimi (URL rusak, skema bukan
// http(s), alamat diblokir proteksi SSRF) — percobaan gagal permanen, tanpa retry.
var ErrWebhookTargetInvalid = errors.New("domain: target webhook tidak valid / diblokir")

// WebhookSender mengirim satu webhook (implementasi: external/webhookhttp dengan proteksi SSRF).
// Mengembalikan status HTTP (0 bila tidak ada respons) dan error koneksi bila ada.
type WebhookSender interface {
	Send(ctx context.Context, url string, headers map[string]string, body []byte) (statusCode int, err error)
}
