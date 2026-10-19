// Package midtrans adalah klien HTTP tipis untuk Midtrans Snap API (sandbox/production),
// mengimplementasikan domain.TopupGateway.
package midtrans

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/itujun/paysim-backend/internal/domain"
)

const (
	sandboxSnapURL    = "https://app.sandbox.midtrans.com/snap/v1/transactions"
	productionSnapURL = "https://app.midtrans.com/snap/v1/transactions"

	// startTimeLayout: format expiry.start_time Snap (terverifikasi ke sandbox).
	startTimeLayout = "2006-01-02 15:04:05 -0700"
	// maxResponseBody: respons Snap hanya beberapa ratus byte; batas mencegah gateway
	// (atau proxy di depannya) membanjiri memori.
	maxResponseBody = 64 << 10
)

type Config struct {
	ServerKey  string
	Production bool
	// NotificationURL opsional: dikirim sebagai X-Override-Notification (menggantikan URL di
	// dashboard untuk transaksi ini) — dipakai dev lokal lewat tunnel.
	NotificationURL string
	// FinishURL opsional: dikirim sebagai callbacks.finish — halaman Snap mengarahkan browser
	// kembali ke sini dengan query ?order_id=..&status_code=..&transaction_status=..
	// Kosong → Finish URL di dashboard Midtrans.
	FinishURL string
	Timeout   time.Duration
}

type Client struct {
	http            *http.Client
	snapURL         string
	serverKey       string
	notificationURL string
	finishURL       string
	timeout         time.Duration
}

var _ domain.TopupGateway = (*Client)(nil)

func New(cfg Config) *Client {
	url := sandboxSnapURL
	if cfg.Production {
		url = productionSnapURL
	}
	return &Client{
		// Tanpa http.Client.Timeout: batas waktu lewat ctx per panggilan agar timeout gateway
		// bisa dibedakan dari ctx pemanggil yang batal.
		http:            &http.Client{},
		snapURL:         url,
		serverKey:       cfg.ServerKey,
		notificationURL: cfg.NotificationURL,
		finishURL:       cfg.FinishURL,
		timeout:         cfg.Timeout,
	}
}

type snapRequest struct {
	TransactionDetails struct {
		OrderID     string `json:"order_id"`
		GrossAmount int64  `json:"gross_amount"` // rupiah utuh: IDR tidak menerima sen
	} `json:"transaction_details"`
	Expiry    *snapExpiry    `json:"expiry,omitempty"`
	Callbacks *snapCallbacks `json:"callbacks,omitempty"`
}

type snapCallbacks struct {
	Finish string `json:"finish"`
}

type snapExpiry struct {
	StartTime string `json:"start_time"`
	Unit      string `json:"unit"`
	Duration  int64  `json:"duration"`
}

type snapResponse struct {
	Token         string   `json:"token"`
	RedirectURL   string   `json:"redirect_url"`
	ErrorMessages []string `json:"error_messages"`
}

// CreatePayment membuat transaksi Snap. Semua kegagalan gateway (timeout, non-201, respons
// rusak) dibungkus domain.ErrGatewayUnavailable; detail aslinya ikut sebagai teks (bukan %w)
// agar timeout gateway tidak terbaca sebagai context.DeadlineExceeded milik request.
func (c *Client) CreatePayment(ctx context.Context, req domain.GatewayPaymentRequest) (domain.GatewayPayment, error) {
	body, err := json.Marshal(newSnapRequest(req, c.finishURL))
	if err != nil {
		return domain.GatewayPayment{}, fmt.Errorf("midtrans: encode request: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.snapURL, bytes.NewReader(body))
	if err != nil {
		return domain.GatewayPayment{}, fmt.Errorf("midtrans: build request: %w", err)
	}
	httpReq.SetBasicAuth(c.serverKey, "") // Basic base64("<server key>:")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.notificationURL != "" {
		httpReq.Header.Set("X-Override-Notification", c.notificationURL)
	}

	res, err := c.http.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil { // ctx pemanggil yang selesai, bukan gateway yang lambat
			return domain.GatewayPayment{}, fmt.Errorf("midtrans: %w", ctx.Err())
		}
		return domain.GatewayPayment{}, gatewayErr("request gagal: %v", err)
	}
	defer func() { _ = res.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBody))
	if err != nil {
		if ctx.Err() != nil {
			return domain.GatewayPayment{}, fmt.Errorf("midtrans: %w", ctx.Err())
		}
		return domain.GatewayPayment{}, gatewayErr("baca respons HTTP %d: %v", res.StatusCode, err)
	}
	var out snapResponse
	decodeErr := json.Unmarshal(raw, &out)

	switch {
	case res.StatusCode != http.StatusCreated:
		msg := strings.Join(out.ErrorMessages, "; ")
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return domain.GatewayPayment{}, gatewayErr("HTTP %d: %s", res.StatusCode, msg)
	case decodeErr != nil:
		return domain.GatewayPayment{}, gatewayErr("respons 201 bukan JSON valid: %v", decodeErr)
	case out.Token == "" || out.RedirectURL == "":
		return domain.GatewayPayment{}, gatewayErr("respons 201 tanpa token/redirect_url")
	}
	return domain.GatewayPayment{Token: out.Token, RedirectURL: out.RedirectURL}, nil
}

func newSnapRequest(req domain.GatewayPaymentRequest, finishURL string) snapRequest {
	var r snapRequest
	r.TransactionDetails.OrderID = req.OrderID
	r.TransactionDetails.GrossAmount = int64(req.Amount) / 100
	if req.Expiry > 0 {
		r.Expiry = &snapExpiry{
			StartTime: req.StartTime.Format(startTimeLayout),
			Unit:      "minute",
			Duration:  int64(req.Expiry / time.Minute),
		}
	}
	if finishURL != "" {
		r.Callbacks = &snapCallbacks{Finish: finishURL}
	}
	return r
}

func gatewayErr(format string, args ...any) error {
	return fmt.Errorf("midtrans: %w: %s", domain.ErrGatewayUnavailable, fmt.Sprintf(format, args...))
}
