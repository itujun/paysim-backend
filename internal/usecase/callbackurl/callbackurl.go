// Package callbackurl memvalidasi URL webhook merchant — satu aturan untuk callback default
// (register merchant) dan override per invoice (create payment).
//
// Ini hanya validasi bentuk. Proteksi SSRF ada di level koneksi saat webhook dikirim (T2.7):
// DNS bisa berubah setelah validasi, jadi menolak IP privat di sini tidak cukup.
package callbackurl

import (
	"net/url"

	"github.com/itujun/paysim-backend/internal/domain"
)

// MaxLen: batas praktis panjang URL.
const MaxLen = 2048

// Validate: URL absolut http(s) dengan host, tanpa userinfo (kredensial tidak boleh tersimpan
// di URL). requireHTTPS (production) menolak http. Error = domain.Invalid field "callback_url".
func Validate(raw string, requireHTTPS bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > MaxLen || u.User != nil {
		return domain.Invalid("callback_url", "harus URL absolut yang valid")
	}
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && !requireHTTPS:
		return nil
	case u.Scheme == "http":
		return domain.Invalid("callback_url", "wajib https")
	default:
		return domain.Invalid("callback_url", "skema harus http atau https")
	}
}
