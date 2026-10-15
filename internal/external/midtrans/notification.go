package midtrans

import (
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/itujun/paysim-backend/internal/domain"
)

// notification adalah field HTTP Notification Midtrans yang dipakai. Semua string mentah:
// gross_amount ("10000.00") wajib dipakai apa adanya untuk signature.
type notification struct {
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status"`
}

// ParseNotification memverifikasi signature notifikasi lalu memetakannya ke domain.
//
// Signature = hex(SHA512(order_id + status_code + gross_amount + ServerKey)), dihitung dari
// string mentah payload dan dibandingkan constant-time. Nominal baru di-parse SETELAH signature
// valid. Urutan ini membuat payload palsu ditolak tanpa menyentuh DB.
func (c *Client) ParseNotification(body []byte) (domain.TopupNotification, error) {
	var n notification
	if err := json.Unmarshal(body, &n); err != nil {
		return domain.TopupNotification{}, fmt.Errorf("midtrans: %w: %w", domain.ErrInvalidNotification, err)
	}
	if n.OrderID == "" || n.StatusCode == "" || n.GrossAmount == "" || n.SignatureKey == "" || n.TransactionStatus == "" {
		return domain.TopupNotification{}, fmt.Errorf("midtrans: %w: field wajib kosong", domain.ErrInvalidNotification)
	}
	if !c.validSignature(n) {
		return domain.TopupNotification{}, fmt.Errorf("midtrans: %w: order_id=%q", domain.ErrInvalidSignature, n.OrderID)
	}

	amount, err := domain.ParseMoney(n.GrossAmount)
	if err != nil {
		return domain.TopupNotification{}, fmt.Errorf("midtrans: %w: gross_amount: %w", domain.ErrInvalidNotification, err)
	}
	return domain.TopupNotification{
		OrderID:       n.OrderID,
		Amount:        amount,
		Status:        topupStatus(n.TransactionStatus, n.FraudStatus),
		GatewayStatus: n.TransactionStatus,
	}, nil
}

func (c *Client) validSignature(n notification) bool {
	got, err := hex.DecodeString(n.SignatureKey)
	if err != nil {
		return false
	}
	want := sha512.Sum512([]byte(n.OrderID + n.StatusCode + n.GrossAmount + c.serverKey))
	return subtle.ConstantTimeCompare(got, want[:]) == 1
}

// topupStatus memetakan transaction_status (+ fraud_status untuk kartu) ke status top-up.
// "" = tidak relevan untuk top-up (refund, chargeback, authorize, status baru) → diabaikan.
func topupStatus(transactionStatus, fraudStatus string) domain.TopupStatus {
	switch transactionStatus {
	case "settlement":
		return domain.TopupSuccess
	case "capture":
		// Kartu: hanya capture yang lolos fraud check yang final. "challenge" menunggu review
		// manual di dashboard Midtrans — tetap pending sampai notifikasi berikutnya.
		if fraudStatus == "accept" {
			return domain.TopupSuccess
		}
		return domain.TopupPending
	case "pending":
		return domain.TopupPending
	case "deny", "cancel", "failure":
		return domain.TopupFailed
	case "expire":
		return domain.TopupExpired
	}
	return ""
}
