package midtrans

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

const testKey = "SB-Mid-server-test"

func newTestClient(t *testing.T, notificationURL string, timeout time.Duration, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(Config{ServerKey: testKey, NotificationURL: notificationURL, Timeout: timeout})
	c.snapURL = srv.URL + "/snap/v1/transactions"
	return c
}

// stall: handler yang tidak pernah menjawab sampai test selesai. t.Context() batal tepat
// sebelum cleanup (srv.Close) — server httptest tidak selalu membatalkan ctx request saat
// klien memutus koneksi, sehingga menunggu r.Context() bisa membuat Close menggantung.
func stall(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(http.ResponseWriter, *http.Request) { <-t.Context().Done() }
}

var jakarta = time.FixedZone("WIB", 7*3600)

func sampleRequest() domain.GatewayPaymentRequest {
	return domain.GatewayPaymentRequest{
		OrderID:   "0199f3a2-0000-7000-8000-000000000001",
		Amount:    50_000_00,
		StartTime: time.Date(2026, 10, 16, 4, 28, 7, 0, jakarta),
		Expiry:    60 * time.Minute,
	}
}

func TestCreatePayment_Success(t *testing.T) {
	var got struct {
		method, path, auth, ctype, accept, override string
		body                                        map[string]any
	}
	c := newTestClient(t, "https://abc.trycloudflare.com/api/webhooks/midtrans", time.Second, func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path = r.Method, r.URL.Path
		got.ctype, got.accept = r.Header.Get("Content-Type"), r.Header.Get("Accept")
		got.override = r.Header.Get("X-Override-Notification")
		user, pass, ok := r.BasicAuth()
		if ok && pass == "" {
			got.auth = user
		}
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"tok-1","redirect_url":"https://app.sandbox.midtrans.com/snap/v4/redirection/tok-1"}`)
	})

	p, err := c.CreatePayment(context.Background(), sampleRequest())
	if err != nil {
		t.Fatal(err)
	}
	if p.Token != "tok-1" || p.RedirectURL != "https://app.sandbox.midtrans.com/snap/v4/redirection/tok-1" {
		t.Errorf("payment = %+v", p)
	}
	if got.method != http.MethodPost || got.path != "/snap/v1/transactions" {
		t.Errorf("request = %s %s", got.method, got.path)
	}
	if got.auth != testKey {
		t.Errorf("basic auth user = %q; want server key dengan password kosong", got.auth)
	}
	if got.ctype != "application/json" || got.accept != "application/json" {
		t.Errorf("Content-Type=%q Accept=%q", got.ctype, got.accept)
	}
	if got.override != "https://abc.trycloudflare.com/api/webhooks/midtrans" {
		t.Errorf("X-Override-Notification = %q", got.override)
	}

	b, _ := json.Marshal(got.body)
	want := `{"expiry":{"duration":60,"start_time":"2026-10-16 04:28:07 +0700","unit":"minute"},` +
		`"transaction_details":{"gross_amount":50000,"order_id":"0199f3a2-0000-7000-8000-000000000001"}}`
	if string(b) != want {
		t.Errorf("body =\n%s\nwant\n%s", b, want)
	}
}

func TestCreatePayment_NoOverrideHeaderWhenEmpty(t *testing.T) {
	present := true
	c := newTestClient(t, "", time.Second, func(w http.ResponseWriter, r *http.Request) {
		_, present = r.Header["X-Override-Notification"]
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"t","redirect_url":"https://x"}`)
	})
	if _, err := c.CreatePayment(context.Background(), sampleRequest()); err != nil {
		t.Fatal(err)
	}
	if present {
		t.Error("X-Override-Notification terkirim walau NotificationURL kosong — URL dashboard tertimpa")
	}
}

func TestCreatePayment_GatewayFailures(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantMsg string
	}{
		{"key ditolak", http.StatusUnauthorized, `{"error_messages":["Access denied due to unauthorized transaction"]}`, "HTTP 401: Access denied"},
		{"validasi", http.StatusBadRequest, `{"error_messages":["a","b"]}`, "HTTP 400: a; b"},
		{"5xx tanpa body JSON", http.StatusBadGateway, `<html>bad gateway</html>`, "HTTP 502: Bad Gateway"},
		{"201 bukan JSON", http.StatusCreated, `oops`, "bukan JSON valid"},
		{"201 tanpa token", http.StatusCreated, `{"redirect_url":"https://x"}`, "tanpa token"},
		{"201 tanpa redirect", http.StatusCreated, `{"token":"t"}`, "tanpa token"},
		{"200 (bukan 201)", http.StatusOK, `{"token":"t","redirect_url":"https://x"}`, "HTTP 200"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, "", time.Second, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			_, err := c.CreatePayment(context.Background(), sampleRequest())
			if !errors.Is(err, domain.ErrGatewayUnavailable) {
				t.Fatalf("err = %v; want ErrGatewayUnavailable", err)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("err = %q; want mengandung %q", err, tt.wantMsg)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Error("server key bocor di pesan error")
			}
		})
	}
}

// Gateway lambat → ErrGatewayUnavailable, BUKAN context.DeadlineExceeded: yang terakhir akan
// dipetakan handler ke 503 "server sibuk", padahal server kita sehat.
func TestCreatePayment_TimeoutIsGatewayError(t *testing.T) {
	c := newTestClient(t, "", 50*time.Millisecond, stall(t))
	start := time.Now()
	_, err := c.CreatePayment(context.Background(), sampleRequest())
	if !errors.Is(err, domain.ErrGatewayUnavailable) {
		t.Fatalf("err = %v; want ErrGatewayUnavailable", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Error("timeout gateway bocor sebagai context.DeadlineExceeded")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("menunggu %v; timeout tidak dipatuhi", d)
	}
}

// ctx pemanggil yang selesai diteruskan apa adanya (handler → 499/503), bukan disamarkan
// sebagai kegagalan gateway.
func TestCreatePayment_CallerContextPropagates(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		want error
	}{
		{"canceled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, context.Canceled},
		{"deadline", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, "", time.Second, stall(t))
			ctx, cancel := tc.ctx()
			defer cancel()
			_, err := c.CreatePayment(ctx, sampleRequest())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
			if errors.Is(err, domain.ErrGatewayUnavailable) {
				t.Error("ctx pemanggil disamarkan sebagai kegagalan gateway")
			}
		})
	}
}

func TestNew_BaseURL(t *testing.T) {
	if got := New(Config{}).snapURL; got != sandboxSnapURL {
		t.Errorf("default = %s; want sandbox", got)
	}
	if got := New(Config{Production: true}).snapURL; got != productionSnapURL {
		t.Errorf("production = %s", got)
	}
}

func TestNewSnapRequest_NoExpiryWhenZero(t *testing.T) {
	req := sampleRequest()
	req.Expiry = 0
	b, _ := json.Marshal(newSnapRequest(req, ""))
	if strings.Contains(string(b), "expiry") {
		t.Errorf("body = %s; expiry harus dihilangkan (default Midtrans)", b)
	}
	if strings.Contains(string(b), "callbacks") {
		t.Errorf("body = %s; callbacks harus dihilangkan bila FinishURL kosong (pakai dashboard)", b)
	}
}

func TestNewSnapRequest_FinishURL(t *testing.T) {
	b, _ := json.Marshal(newSnapRequest(sampleRequest(), "https://paysim.example/user/topups/finish"))
	if !strings.Contains(string(b), `"callbacks":{"finish":"https://paysim.example/user/topups/finish"}`) {
		t.Errorf("body = %s; callbacks.finish tidak terkirim", b)
	}
}
