package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Merchant adalah profil bisnis milik User ber-role merchant.
// Akses Payment API memakai API key (server-to-server), terpisah dari login dashboard (JWT).
type Merchant struct {
	ID           uuid.UUID
	UserID       uuid.UUID
	BusinessName string
	APIKeyHash   string // SHA-256 hex dari API key; plaintext hanya ditampilkan sekali saat register
	CallbackURL  string
	// WebhookSecretEnc: secret HMAC webhook terenkripsi (SecretCipher). nil = belum punya
	// (merchant lama sebelum T2.6) — webhook tidak dikirim tanpa tanda tangan.
	WebhookSecretEnc []byte
	Balance          Money
	// OwnerActive: users.is_active pemilik merchant (dibaca di query yang sama, JOIN users).
	// Selalu terisi dari jalur baca MerchantReader; tidak bermakna pada hasil CreateWithMerchant.
	OwnerActive bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ErrMerchantInactive: pemilik merchant dinonaktifkan — invoice-nya tidak bisa dibayar (uang
// tidak boleh masuk ke akun yang dibekukan).
var ErrMerchantInactive = errors.New("domain: merchant dinonaktifkan")

// Debit mengurangi saldo merchant (refund, T2.11). Aturan sama dengan Wallet.Debit.
func (m *Merchant) Debit(amount Money) error {
	b, err := debit(m.Balance, amount)
	if err != nil {
		return err
	}
	m.Balance = b
	return nil
}

// Credit menambah saldo merchant (pembayaran invoice), ditolak bila melewati MaxMoney.
func (m *Merchant) Credit(amount Money) error {
	b, err := credit(m.Balance, amount)
	if err != nil {
		return err
	}
	m.Balance = b
	return nil
}

// MerchantReader membaca merchant di luar transaksi saldo. ErrNotFound bila tidak ada.
type MerchantReader interface {
	// GetByID: merchant pemilik invoice (halaman checkout menampilkan nama bisnisnya).
	GetByID(ctx context.Context, id uuid.UUID) (Merchant, error)
	// GetByUserID: merchant milik user (role merchant, 1:1) — jalur dashboard (JWT).
	GetByUserID(ctx context.Context, userID uuid.UUID) (Merchant, error)
	// GetByAPIKeyHash: lookup lewat index UNIQUE api_key_hash — jalur Payment API (API key).
	GetByAPIKeyHash(ctx context.Context, hash string) (Merchant, error)
}

// MerchantSettingsRepository: pengaturan merchant di luar transaksi saldo.
type MerchantSettingsRepository interface {
	// SetWebhookSecret mengganti secret webhook terenkripsi. ErrNotFound bila merchant tidak ada.
	SetWebhookSecret(ctx context.Context, merchantID uuid.UUID, enc []byte) error
	// SetAPIKeyHash mengganti hash API key (key lama langsung tidak berlaku). ErrNotFound bila tidak ada.
	SetAPIKeyHash(ctx context.Context, merchantID uuid.UUID, hash string) error
	// SetCallbackURL mengganti callback default (untuk invoice baru). ErrNotFound bila tidak ada.
	SetCallbackURL(ctx context.Context, merchantID uuid.UUID, url string) error
}

// SecretCipher mengenkripsi secret yang harus bisa dibaca kembali (secret HMAC webhook).
// Implementasi: pkg/secretbox (AES-256-GCM). Open gagal = kunci salah / data rusak.
type SecretCipher interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(ciphertext []byte) ([]byte, error)
}

// WebhookSecretPrefix menandai secret webhook PaySim (mudah dikenali bila bocor).
const WebhookSecretPrefix = "whsec_"

// MerchantTxRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx (saldo merchant
// hanya berubah setelah barisnya dikunci). Urutan lock kanonik jalur invoice:
// payment_requests → wallets → merchants.
type MerchantTxRepository interface {
	// LockByID mengunci merchant (FOR NO KEY UPDATE) beserta status pemiliknya. ErrNotFound bila tidak ada.
	LockByID(ctx context.Context, id uuid.UUID) (Merchant, error)
	// UpdateBalance menyimpan saldo absolut hasil Debit/Credit. ErrNotFound bila tidak ada.
	UpdateBalance(ctx context.Context, id uuid.UUID, newBalance Money) error
}
