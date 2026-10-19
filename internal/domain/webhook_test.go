package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewWebhookLog_Envelope(t *testing.T) {
	now := time.Date(2026, 10, 20, 10, 0, 0, 123_456_789, time.UTC)
	pid := uuid.Must(uuid.NewV7())
	w, err := NewWebhookLog(uuid.Must(uuid.NewV7()), &pid, WebhookPaymentSucceeded, "https://x.test", map[string]string{"k": "v"}, now)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		ID        uuid.UUID         `json:"id"`
		Type      string            `json:"type"`
		CreatedAt time.Time         `json:"created_at"`
		Data      map[string]string `json:"data"`
	}
	if err := json.Unmarshal(w.Payload, &env); err != nil {
		t.Fatal(err)
	}
	if env.ID != w.ID || env.Type != "payment.succeeded" || env.Data["k"] != "v" || !env.CreatedAt.Equal(now.Truncate(time.Microsecond)) {
		t.Errorf("envelope = %+v", env)
	}
	if w.Status != WebhookPending || w.NextRetryAt == nil || !w.NextRetryAt.Equal(w.CreatedAt) || w.AttemptCount != 0 {
		t.Errorf("event baru harus pending & langsung jatuh tempo: %+v", w)
	}
	if _, err := NewWebhookLog(uuid.Nil, nil, WebhookPaymentSucceeded, "https://x.test", nil, now); err == nil {
		t.Error("tanpa merchant diterima")
	}
}

func TestWebhookLog_Record(t *testing.T) {
	policy := RetryPolicy{MaxAttempts: 3, Base: 10 * time.Second}
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		attempt int
		a       WebhookAttempt
		status  WebhookStatus
		next    time.Duration // 0 = NextRetryAt nil
	}{
		{"200", 1, WebhookAttempt{StatusCode: 200}, WebhookDelivered, 0},
		{"204", 1, WebhookAttempt{StatusCode: 204}, WebhookDelivered, 0},
		{"302 bukan sukses", 1, WebhookAttempt{StatusCode: 302}, WebhookRetrying, 10 * time.Second},
		{"404", 2, WebhookAttempt{StatusCode: 404}, WebhookRetrying, 20 * time.Second},
		{"500 percobaan terakhir", 3, WebhookAttempt{StatusCode: 500}, WebhookFailed, 0},
		{"timeout", 1, WebhookAttempt{Err: "timeout"}, WebhookRetrying, 10 * time.Second},
		{"permanen", 1, WebhookAttempt{Err: "diblokir", Permanent: true}, WebhookFailed, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := WebhookLog{Status: WebhookPending, AttemptCount: tc.attempt}
			w.Record(tc.a, policy, now, nil)
			if w.Status != tc.status || (tc.next == 0) != (w.NextRetryAt == nil) ||
				(tc.next != 0 && !w.NextRetryAt.Equal(now.Add(tc.next))) {
				t.Fatalf("status %s next %v; want %s +%v", w.Status, w.NextRetryAt, tc.status, tc.next)
			}
			if (w.Status == WebhookDelivered) != (w.DeliveredAt != nil) || w.LastAttemptedAt == nil {
				t.Errorf("delivered_at/last_attempted_at salah: %+v", w)
			}
			if tc.a.StatusCode != 0 && (w.ResponseStatusCode == nil || *w.ResponseStatusCode != tc.a.StatusCode) {
				t.Errorf("response_status_code = %v", w.ResponseStatusCode)
			}
			if !tc.a.Succeeded() && w.LastError == nil {
				t.Error("gagal tanpa last_error")
			}
		})
	}
}

func TestRetryPolicy_Delay(t *testing.T) {
	p := RetryPolicy{Base: 30 * time.Second, Jitter: 0.2}
	for attempt, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute, 4: 4 * time.Minute} {
		if got := p.Delay(attempt, nil); got != want {
			t.Errorf("attempt %d: %v; want %v", attempt, got, want)
		}
	}
	if lo, hi := p.Delay(1, func() float64 { return 0 }), p.Delay(1, func() float64 { return 1 }); lo != 24*time.Second || hi != 36*time.Second {
		t.Errorf("jitter ±20%%: %v..%v; want 24s..36s", lo, hi)
	}
	if d := (RetryPolicy{Base: time.Second}).Delay(1000, nil); d <= 0 {
		t.Errorf("attempt besar overflow: %v", d)
	}
	long := WebhookLog{Status: WebhookPending, AttemptCount: 1}
	long.Record(WebhookAttempt{Err: string(make([]byte, 2000))}, RetryPolicy{MaxAttempts: 5, Base: time.Second}, time.Now(), nil)
	if len(*long.LastError) != maxLastErrorLen {
		t.Errorf("last_error %d karakter; want dipotong %d", len(*long.LastError), maxLastErrorLen)
	}
}
