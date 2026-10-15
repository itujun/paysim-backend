package midtrans

import (
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/itujun/paysim-backend/internal/domain"
)

// sign menghitung signature_key persis seperti Midtrans.
func sign(orderID, statusCode, grossAmount, key string) string {
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + key))
	return hex.EncodeToString(sum[:])
}

func payload(t *testing.T, fields map[string]string) []byte {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// validFields: bentuk payload settlement Midtrans (field lain diabaikan parser).
func validFields() map[string]string {
	f := map[string]string{
		"order_id": "0199f3a2-0000-7000-8000-000000000001", "status_code": "200", "gross_amount": "50000.00",
		"transaction_status": "settlement", "fraud_status": "accept", "payment_type": "bank_transfer",
		"transaction_id": "9aed5972-5b6a-401e-894b-a32c91ed1a3a", "currency": "IDR",
	}
	f["signature_key"] = sign(f["order_id"], f["status_code"], f["gross_amount"], testKey)
	return f
}

func TestParseNotification_Valid(t *testing.T) {
	n, err := New(Config{ServerKey: testKey}).ParseNotification(payload(t, validFields()))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.TopupNotification{
		OrderID: "0199f3a2-0000-7000-8000-000000000001", Amount: 50_000_00,
		Status: domain.TopupSuccess, GatewayStatus: "settlement",
	}
	if n != want {
		t.Errorf("notification = %+v; want %+v", n, want)
	}
}

// Signature harus diverifikasi dari string mentah: "50000.00" dan "50000" bernilai sama tetapi
// signature berbeda — parser tidak boleh menormalisasi nominal sebelum verifikasi.
func TestParseNotification_SignatureTampering(t *testing.T) {
	c := New(Config{ServerKey: testKey})
	tamper := map[string]func(map[string]string){
		"nominal diubah":      func(f map[string]string) { f["gross_amount"] = "5000000.00" },
		"nominal format lain": func(f map[string]string) { f["gross_amount"] = "50000" },
		"order_id diubah":     func(f map[string]string) { f["order_id"] = "0199f3a2-0000-7000-8000-000000000002" },
		"status_code diubah":  func(f map[string]string) { f["status_code"] = "201" },
		"ditandatangani key lain": func(f map[string]string) {
			f["signature_key"] = sign(f["order_id"], f["status_code"], f["gross_amount"], "SB-Mid-server-lain")
		},
		"signature bukan hex":   func(f map[string]string) { f["signature_key"] = strings.Repeat("z", 128) },
		"signature terpotong":   func(f map[string]string) { f["signature_key"] = f["signature_key"][:64] },
		"signature kepanjangan": func(f map[string]string) { f["signature_key"] += "00" },
	}
	for name, mutate := range tamper {
		t.Run(name, func(t *testing.T) {
			f := validFields()
			mutate(f)
			_, err := c.ParseNotification(payload(t, f))
			if !errors.Is(err, domain.ErrInvalidSignature) {
				t.Fatalf("err = %v; want ErrInvalidSignature", err)
			}
		})
	}
}

// transaction_status/fraud_status TIDAK termasuk signature (sesuai rumus Midtrans), jadi
// pemetaannya diuji terpisah; signature tetap valid untuk tiap kombinasi.
func TestParseNotification_StatusMapping(t *testing.T) {
	c := New(Config{ServerKey: testKey})
	for _, tc := range []struct {
		status, fraud string
		want          domain.TopupStatus
	}{
		{"settlement", "", domain.TopupSuccess},
		{"capture", "accept", domain.TopupSuccess},
		{"capture", "challenge", domain.TopupPending},
		{"capture", "", domain.TopupPending},
		{"pending", "", domain.TopupPending},
		{"deny", "", domain.TopupFailed},
		{"cancel", "", domain.TopupFailed},
		{"failure", "", domain.TopupFailed},
		{"expire", "", domain.TopupExpired},
		{"refund", "", ""},
		{"chargeback", "", ""},
		{"authorize", "", ""},
	} {
		t.Run(tc.status+"/"+tc.fraud, func(t *testing.T) {
			f := validFields()
			f["transaction_status"], f["fraud_status"] = tc.status, tc.fraud
			n, err := c.ParseNotification(payload(t, f))
			if err != nil {
				t.Fatal(err)
			}
			if n.Status != tc.want || n.GatewayStatus != tc.status {
				t.Errorf("status = %q (gateway %q); want %q", n.Status, n.GatewayStatus, tc.want)
			}
		})
	}
}

func TestParseNotification_Invalid(t *testing.T) {
	c := New(Config{ServerKey: testKey})
	cases := map[string][]byte{
		"bukan JSON":      []byte(`order_id=1`),
		"array":           []byte(`[]`),
		"field kosong":    payload(t, map[string]string{"order_id": "x"}),
		"tanpa status":    func() []byte { f := validFields(); delete(f, "transaction_status"); return payload(t, f) }(),
		"tanpa signature": func() []byte { f := validFields(); delete(f, "signature_key"); return payload(t, f) }(),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := c.ParseNotification(body); !errors.Is(err, domain.ErrInvalidNotification) {
				t.Fatalf("err = %v; want ErrInvalidNotification", err)
			}
		})
	}

	// gross_amount rusak tapi signature valid (gateway mengirim format tak terduga) → invalid,
	// bukan panic / nominal nol.
	f := validFields()
	f["gross_amount"] = "1e5"
	f["signature_key"] = sign(f["order_id"], f["status_code"], f["gross_amount"], testKey)
	if _, err := c.ParseNotification(payload(t, f)); !errors.Is(err, domain.ErrInvalidNotification) {
		t.Fatalf("gross_amount rusak: err = %v; want ErrInvalidNotification", err)
	}
}

// Bentuk payload ASLI Midtrans Sandbox (ditangkap lewat tunnel saat T1.14, notifikasi expire
// VA BCA); hanya signature_key dihitung ulang dengan testKey. Catatan: notifikasi expire
// membawa status_code "202", bukan "407" seperti respons API expire.
const realExpireNotification = `{"va_numbers":[{"va_number":"74440926009451934394259","bank":"bca"}],` +
	`"transaction_time":"2026-10-16 04:53:06","transaction_status":"expire",` +
	`"transaction_id":"d39cbb71-8209-4b34-96e8-2212905606f5","status_message":"midtrans payment notification",` +
	`"status_code":"202","signature_key":"%s","payment_type":"bank_transfer","payment_amounts":[],` +
	`"order_id":"01a1418d-fbeb-77b9-94ae-1f879a9da7ab","merchant_id":"G248374440","gross_amount":"30000.00",` +
	`"fraud_status":"accept","expiry_time":"2026-10-17 04:53:06","customer_details":{},"currency":"IDR"}`

func TestParseNotification_RealPayloadShape(t *testing.T) {
	body := fmt.Sprintf(realExpireNotification, sign("01a1418d-fbeb-77b9-94ae-1f879a9da7ab", "202", "30000.00", testKey))
	n, err := New(Config{ServerKey: testKey}).ParseNotification([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := domain.TopupNotification{
		OrderID: "01a1418d-fbeb-77b9-94ae-1f879a9da7ab", Amount: 30_000_00,
		Status: domain.TopupExpired, GatewayStatus: "expire",
	}
	if n != want {
		t.Errorf("notification = %+v; want %+v", n, want)
	}
}
