// Package webhookhttp mengirim webhook PaySim → merchant lewat HTTP dengan proteksi SSRF.
//
// Callback URL diisi merchant, jadi server PaySim tidak boleh dipakai sebagai proxy ke jaringan
// internal (metadata cloud 169.254.169.254, Postgres/Redis di network compose, localhost).
// Pemeriksaan di net.Dialer.Control — SETELAH DNS di-resolve, pada IP yang benar-benar didial —
// sehingga tahan DNS rebinding (validasi URL saat register tidak cukup: DNS bisa berubah).
package webhookhttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

// maxResponseBody: body respons merchant dibaca terbatas (lalu dibuang) — koneksi bisa dipakai
// ulang tanpa membiarkan merchant membuat worker membaca data tanpa batas.
const maxResponseBody = 4 << 10

type Config struct {
	Timeout time.Duration // per percobaan (koneksi + header + body)
	// AllowPrivate: izinkan target loopback/privat — HANYA untuk dev lokal (callback localhost).
	AllowPrivate bool
	UserAgent    string
}

type Sender struct {
	client  *http.Client
	timeout time.Duration
	ua      string
}

var _ domain.WebhookSender = (*Sender)(nil)

// errBlocked dibungkus ErrWebhookTargetInvalid agar percobaan gagal permanen.
var errBlocked = fmt.Errorf("%w: alamat tujuan diblokir (jaringan privat/lokal)", domain.ErrWebhookTargetInvalid)

func New(cfg Config) *Sender {
	dialer := &net.Dialer{Timeout: cfg.Timeout}
	if !cfg.AllowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errBlocked
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || Blocked(ip) {
				return errBlocked
			}
			return nil
		}
	}
	transport := &http.Transport{
		Proxy:                 nil, // tanpa HTTP(S)_PROXY dari env: proxy akan mem-bypass Control
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   cfg.Timeout,
		ResponseHeaderTimeout: cfg.Timeout,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "PaySim-Webhook/1.0"
	}
	return &Sender{
		client: &http.Client{
			Transport: transport,
			// Redirect tidak diikuti: 3xx = gagal (dicatat) — redirect ke alamat internal tidak
			// bisa dipakai menembus proteksi, dan merchant memperbaiki callback URL-nya.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		timeout: cfg.Timeout,
		ua:      ua,
	}
}

// Blocked: IP yang tidak boleh dituju webhook (loopback, privat RFC1918/ULA, link-local termasuk
// metadata cloud, CGNAT, unspecified, multicast, broadcast). IPv4-in-IPv6 dibuka dulu.
func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "jaringan ini"
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),      // benchmarking
	netip.MustParsePrefix("255.255.255.255/32"), // broadcast
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 — bisa memetakan ke IPv4 privat
}

func (s *Sender) Send(ctx context.Context, rawURL string, headers map[string]string, body []byte) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return 0, fmt.Errorf("%w: URL %q", domain.ErrWebhookTargetInvalid, rawURL)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", domain.ErrWebhookTargetInvalid, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", s.ua)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, domain.ErrWebhookTargetInvalid) {
			return 0, errBlocked
		}
		// Detail koneksi tanpa URL lengkap (bisa memuat token di query).
		return 0, fmt.Errorf("gagal mengirim ke %s: %w", u.Host, unwrapURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBody))
	return resp.StatusCode, nil
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
