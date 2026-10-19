// Package webhooksig menandatangani & memverifikasi webhook PaySim → merchant (pola Stripe):
//
//	PaySim-Signature: t=<unix detik>,v1=<hex HMAC-SHA256(secret, "<t>." + body)>
//
// Timestamp ikut ditandatangani: webhook lama yang direkam tidak bisa diputar ulang di luar
// toleransi waktu, dan body tidak bisa dipasangkan dengan timestamp lain.
package webhooksig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

const Header = "PaySim-Signature"

// DefaultTolerance: selisih waktu maksimum yang diterima Verify (disarankan untuk merchant).
const DefaultTolerance = 5 * time.Minute

var (
	ErrMalformed = errors.New("webhooksig: header signature tidak valid")
	ErrMismatch  = errors.New("webhooksig: signature tidak cocok")
	ErrExpired   = errors.New("webhooksig: timestamp di luar toleransi")
)

// Sign menghasilkan nilai header untuk body yang PERSIS akan dikirim.
func Sign(secret []byte, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac(secret, ts, body))
}

// Verify: dipakai merchant (dan test) untuk memeriksa webhook. Perbandingan constant-time.
func Verify(secret []byte, header string, body []byte, now time.Time, tolerance time.Duration) error {
	var ts, sig string
	for part := range strings.SplitSeq(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		switch {
		case !ok:
			return ErrMalformed
		case k == "t":
			ts = v
		case k == "v1":
			sig = v
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	want, decErr := hex.DecodeString(sig)
	if err != nil || decErr != nil || sig == "" {
		return ErrMalformed
	}
	if !hmac.Equal(want, mac(secret, ts, body)) {
		return ErrMismatch
	}
	if d := now.Sub(time.Unix(sec, 0)); d > tolerance || d < -tolerance {
		return ErrExpired
	}
	return nil
}

func mac(secret []byte, ts string, body []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(ts))
	h.Write([]byte{'.'})
	h.Write(body)
	return h.Sum(nil)
}
