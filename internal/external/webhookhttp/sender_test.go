package webhookhttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

func TestBlocked(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.8.8.8", "::1", "10.0.0.5", "172.16.0.1", "172.31.255.255", "192.168.1.10",
		"169.254.169.254", "100.64.0.1", "0.0.0.0", "0.1.2.3", "::", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:100.64.0.1", "::ffff:198.18.0.1",
		"fc00::1", "fd12::1", "fe80::1", "224.0.0.1", "ff02::1", "255.255.255.255", "198.18.0.1", "64:ff9b::a00:1",
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1", "2606:4700::1111", "::ffff:8.8.8.8"}
	for _, s := range blocked {
		if !Blocked(netip.MustParseAddr(s)) {
			t.Errorf("%s tidak diblokir", s)
		}
	}
	for _, s := range allowed {
		if Blocked(netip.MustParseAddr(s)) {
			t.Errorf("%s diblokir (publik)", s)
		}
	}
}

func TestSend_BlocksPrivateTargetsBeforeConnecting(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	s := New(Config{Timeout: time.Second})
	// IP literal dan hostname (localhost di-resolve dulu, baru diperiksa — tahan DNS rebinding).
	for _, u := range []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)} {
		status, err := s.Send(context.Background(), u, nil, []byte(`{}`))
		if status != 0 || !errors.Is(err, domain.ErrWebhookTargetInvalid) {
			t.Errorf("%s: status %d err %v; want diblokir permanen", u, status, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("server menerima %d request walau diblokir", hits.Load())
	}
}

func TestSend_DeliversExactBodyAndHeaders(t *testing.T) {
	var got struct {
		body               string
		ct, ua, sig, event string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.body, got.ct, got.ua = string(b), r.Header.Get("Content-Type"), r.Header.Get("User-Agent")
		got.sig, got.event = r.Header.Get("PaySim-Signature"), r.Header.Get("PaySim-Event-Id")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	s := New(Config{Timeout: time.Second, AllowPrivate: true})
	body := []byte(`{"id":"e1","type":"payment.succeeded"}`)
	status, err := s.Send(context.Background(), srv.URL+"/hook", map[string]string{"PaySim-Signature": "t=1,v1=ab", "PaySim-Event-Id": "e1"}, body)
	if err != nil || status != http.StatusAccepted {
		t.Fatalf("status %d err %v", status, err)
	}
	if got.body != string(body) || got.ct != "application/json" || got.ua != "PaySim-Webhook/1.0" || got.sig != "t=1,v1=ab" || got.event != "e1" {
		t.Errorf("request diterima: %+v", got)
	}
}

func TestSend_DoesNotFollowRedirects(t *testing.T) {
	var internalHits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { internalHits.Add(1) }))
	defer internal.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	status, err := New(Config{Timeout: time.Second, AllowPrivate: true}).Send(context.Background(), redirector.URL, nil, []byte(`{}`))
	if err != nil || status != http.StatusTemporaryRedirect || internalHits.Load() != 0 {
		t.Fatalf("status %d err %v hits %d; want 307 tanpa diikuti", status, err, internalHits.Load())
	}
}

func TestSend_TimeoutIsRetryable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	status, err := New(Config{Timeout: 100 * time.Millisecond, AllowPrivate: true}).Send(context.Background(), srv.URL, nil, []byte(`{}`))
	if status != 0 || err == nil || errors.Is(err, domain.ErrWebhookTargetInvalid) {
		t.Fatalf("status %d err %v; want error sementara (bisa di-retry)", status, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("timeout tidak dipatuhi")
	}
}

func TestSend_InvalidURLIsPermanent(t *testing.T) {
	s := New(Config{Timeout: time.Second})
	for _, u := range []string{"ftp://toko.test/x", "/relatif", "https://u:p@toko.test/x", "http://%zz"} {
		if _, err := s.Send(context.Background(), u, nil, nil); !errors.Is(err, domain.ErrWebhookTargetInvalid) {
			t.Errorf("%q: err %v", u, err)
		}
	}
}
