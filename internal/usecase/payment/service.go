// Package payment berisi logika bisnis payment request (invoice) merchant: create (T2.2),
// checkout (T2.4).
package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/itujun/paysim-backend/internal/domain"
	"github.com/itujun/paysim-backend/internal/usecase/callbackurl"
)

// ErrMerchantMissing: principal ber-role merchant tanpa baris merchants. Register membuat
// keduanya atomik, jadi ini inkonsistensi data → 500, bukan 404 (sama dengan ErrWalletMissing).
var ErrMerchantMissing = errors.New("payment: user merchant tidak punya profil merchant (inkonsistensi data)")

type Deps struct {
	Merchants domain.MerchantReader
	Payments  domain.PaymentRequestRepository
	Wallets   domain.WalletReader // checkout: wallet pembayar
	Tx        domain.TxManager    // checkout: debit wallet + credit merchant atomik
	// Notifier dibangunkan setelah COMMIT checkout agar webhook langsung dikirim (tanpa menunggu
	// polling worker). nil = hanya polling. Kehilangan sinyal aman: event sudah di outbox.
	Notifier Notifier
	Now      func() time.Time // nil = time.Now; diganti di test
}

// Notifier: sinyal non-blocking ke dispatcher webhook (worker).
type Notifier interface{ Notify() }

type Config struct {
	// RequireHTTPSCallback: callback_url override wajib https (production), sama dengan register.
	RequireHTTPSCallback bool
}

type Service struct {
	merchants domain.MerchantReader
	payments  domain.PaymentRequestRepository
	wallets   domain.WalletReader
	tx        domain.TxManager
	notifier  Notifier
	cfg       Config
	now       func() time.Time
}

func NewService(d Deps, cfg Config) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{merchants: d.Merchants, payments: d.Payments, wallets: d.Wallets, tx: d.Tx, notifier: d.Notifier, cfg: cfg, now: d.Now}
}

// CreateInput: satu bentuk untuk dua jalur (Payment API dengan API key & dashboard dengan JWT);
// MerchantUserID selalu dari Principal, bukan dari body.
type CreateInput struct {
	MerchantUserID uuid.UUID
	Amount         domain.Money
	Description    string // di-trim; kosong = tanpa deskripsi
	CallbackURL    string // kosong = callback default merchant
	ExpiresIn      *int64 // detik; nil = domain.DefaultPaymentTTL
}

// Create membuat invoice pending milik merchant pemanggil. Tidak ada uang berpindah, jadi
// tanpa transaksi DB: satu INSERT.
func (s *Service) Create(ctx context.Context, in CreateInput) (domain.PaymentRequest, error) {
	in.Description = strings.TrimSpace(in.Description)
	in.CallbackURL = strings.TrimSpace(in.CallbackURL)
	ttl, err := s.validateCreate(in)
	if err != nil {
		return domain.PaymentRequest{}, err
	}

	m, err := s.merchants.GetByUserID(ctx, in.MerchantUserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.PaymentRequest{}, fmt.Errorf("%w: user_id=%s", ErrMerchantMissing, in.MerchantUserID)
	}
	if err != nil {
		return domain.PaymentRequest{}, err
	}
	// Auth stateless (JWT ≤ 15 menit) / API key tidak membawa status akun: dicek di sini.
	if !m.OwnerActive {
		return domain.PaymentRequest{}, domain.ErrAccountInactive
	}

	callback := in.CallbackURL
	if callback == "" {
		callback = m.CallbackURL
	}
	p, err := domain.NewPaymentRequest(domain.NewPaymentRequestParams{
		MerchantID: m.ID, Amount: in.Amount, Description: in.Description, CallbackURL: callback, TTL: ttl,
	}, s.now())
	if err != nil { // input sudah divalidasi: sisa error = bug
		return domain.PaymentRequest{}, fmt.Errorf("payment: new payment request: %w", err)
	}
	if err := s.payments.Create(ctx, p); err != nil {
		return domain.PaymentRequest{}, err
	}
	return p, nil
}

// validateCreate: aturan isi per field (urutan = urutan field di request), pesan untuk klien.
// Mengembalikan TTL hasil expires_in (0 = default domain).
func (s *Service) validateCreate(in CreateInput) (time.Duration, error) {
	if in.Amount <= 0 {
		return 0, domain.Invalid("amount", "harus lebih dari 0")
	}
	if utf8.RuneCountInString(in.Description) > domain.MaxPaymentDescriptionLen {
		return 0, domain.Invalid("description", "maksimal %d karakter", domain.MaxPaymentDescriptionLen)
	}
	if in.CallbackURL != "" {
		if err := callbackurl.Validate(in.CallbackURL, s.cfg.RequireHTTPSCallback); err != nil {
			return 0, err
		}
	}
	if in.ExpiresIn == nil {
		return 0, nil
	}
	minS, maxS := int64(domain.MinPaymentTTL/time.Second), int64(domain.MaxPaymentTTL/time.Second)
	if *in.ExpiresIn < minS || *in.ExpiresIn > maxS {
		return 0, domain.Invalid("expires_in", "harus %d-%d detik (5 menit - 7 hari)", minS, maxS)
	}
	return time.Duration(*in.ExpiresIn) * time.Second, nil
}

// ExpireDue: satu putaran scanner auto-expire (T2.3). Batch diulang sampai batch terakhir tidak
// penuh, dengan satu titik waktu untuk seluruh putaran. Mengembalikan total invoice yang ditandai
// expired (termasuk yang sudah diproses sebelum error).
func (s *Service) ExpireDue(ctx context.Context, batch int) (int, error) {
	if batch <= 0 {
		return 0, fmt.Errorf("payment: expire due: batch %d harus > 0", batch)
	}
	now := s.now()
	total := 0
	for {
		n, err := s.payments.ExpireDue(ctx, now, batch)
		total += n
		if err != nil || n < batch {
			return total, err
		}
	}
}
