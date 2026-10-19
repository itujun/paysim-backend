package domain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
)

// TransactionType adalah jenis entri ledger. Nilainya identik dengan CHECK constraint
// transactions.type (dijaga test di repository/postgres).
type TransactionType string

const (
	TransactionTopup          TransactionType = "topup"
	TransactionTopupSimulated TransactionType = "topup_simulated"
	TransactionTransferIn     TransactionType = "transfer_in"
	TransactionTransferOut    TransactionType = "transfer_out"
	TransactionPaymentIn      TransactionType = "payment_in"  // merchant menerima pembayaran
	TransactionPaymentOut     TransactionType = "payment_out" // user membayar invoice
	TransactionRefundIn       TransactionType = "refund_in"   // user menerima refund
	TransactionRefundOut      TransactionType = "refund_out"  // merchant mengembalikan dana
)

// Direction: arah pergerakan saldo pemilik entri. Amount selalu positif, arah ditentukan tipe.
type Direction string

const (
	DirectionCredit Direction = "credit"
	DirectionDebit  Direction = "debit"
)

type ownerKind int

const (
	ownerWallet ownerKind = iota + 1
	ownerMerchant
)

// transactionTypes: satu sumber aturan per tipe — arah saldo, jenis pemilik yang sah, dan
// apakah entri wajib menunjuk invoice (payment_request_id; chk_transactions_payment_request).
var transactionTypes = map[TransactionType]struct {
	dir     Direction
	owner   ownerKind
	invoice bool
}{
	TransactionTopup:          {DirectionCredit, ownerWallet, false},
	TransactionTopupSimulated: {DirectionCredit, ownerWallet, false},
	TransactionTransferIn:     {DirectionCredit, ownerWallet, false},
	TransactionTransferOut:    {DirectionDebit, ownerWallet, false},
	TransactionPaymentIn:      {DirectionCredit, ownerMerchant, true},
	TransactionPaymentOut:     {DirectionDebit, ownerWallet, true},
	TransactionRefundIn:       {DirectionCredit, ownerWallet, true},
	TransactionRefundOut:      {DirectionDebit, ownerMerchant, true},
}

// TransactionTypes mengembalikan semua tipe yang sah, terurut.
func TransactionTypes() []TransactionType { return slices.Sorted(maps.Keys(transactionTypes)) }

func (t TransactionType) Valid() bool {
	_, ok := transactionTypes[t]
	return ok
}

// WalletOwned: tipe yang sah untuk entri wallet (bukan merchant).
func (t TransactionType) WalletOwned() bool {
	spec, ok := transactionTypes[t]
	return ok && spec.owner == ownerWallet
}

// Direction mengembalikan "" untuk tipe yang tidak valid.
func (t TransactionType) Direction() Direction { return transactionTypes[t].dir }

// Transaction adalah satu baris ledger (immutable, append-only). Tepat satu dari WalletID /
// MerchantID terisi (chk_exactly_one_owner). Buat lewat NewWalletEntry / NewMerchantEntry.
type Transaction struct {
	ID               uuid.UUID
	WalletID         *uuid.UUID
	MerchantID       *uuid.UUID
	PaymentRequestID *uuid.UUID // terisi untuk payment/refund
	Type             TransactionType
	Amount           Money // selalu > 0
	BalanceAfter     Money // snapshot saldo pemilik setelah entri ini
	ReferenceID      *uuid.UUID
	CreatedAt        time.Time
}

// EntryRef mengaitkan entri dengan event asalnya. ReferenceID menyatukan baris-baris dari
// satu event (mis. dua sisi transfer); untuk top-up menunjuk topups.id.
type EntryRef struct {
	ReferenceID      *uuid.UUID
	PaymentRequestID *uuid.UUID
}

var ErrInvalidTransaction = errors.New("domain: entri ledger tidak valid")

// NewWalletEntry membuat entri ledger untuk wallet yang SUDAH di-Debit/Credit:
// BalanceAfter diambil dari w.Balance.
func NewWalletEntry(w Wallet, typ TransactionType, amount Money, ref EntryRef) (Transaction, error) {
	return newEntry(Transaction{WalletID: new(w.ID), BalanceAfter: w.Balance}, typ, amount, ref)
}

// NewMerchantEntry membuat entri ledger untuk merchant yang saldonya SUDAH diubah.
func NewMerchantEntry(m Merchant, typ TransactionType, amount Money, ref EntryRef) (Transaction, error) {
	return newEntry(Transaction{MerchantID: new(m.ID), BalanceAfter: m.Balance}, typ, amount, ref)
}

func newEntry(t Transaction, typ TransactionType, amount Money, ref EntryRef) (Transaction, error) {
	t.Type, t.Amount, t.ReferenceID, t.PaymentRequestID = typ, amount, ref.ReferenceID, ref.PaymentRequestID
	if err := t.Validate(); err != nil {
		return Transaction{}, err
	}
	return t, nil
}

// Validate memeriksa invarian entri: cerminan CHECK constraint di DB, ditambah aturan
// pemilik per tipe (mis. transfer_in hanya untuk wallet) yang tidak ada di DB.
// Dipanggil juga oleh repository sebelum INSERT.
func (t Transaction) Validate() error {
	spec, ok := transactionTypes[t.Type]
	hasWallet, hasMerchant := isSet(t.WalletID), isSet(t.MerchantID)
	switch {
	case !ok:
		return fmt.Errorf("%w: tipe %q tidak dikenal", ErrInvalidTransaction, t.Type)
	case hasWallet == hasMerchant:
		return fmt.Errorf("%w: harus tepat satu pemilik (wallet atau merchant)", ErrInvalidTransaction)
	case hasMerchant != (spec.owner == ownerMerchant):
		return fmt.Errorf("%w: tipe %q bukan untuk pemilik ini", ErrInvalidTransaction, t.Type)
	case isSet(t.PaymentRequestID) != spec.invoice:
		return fmt.Errorf("%w: payment_request_id wajib tepat untuk entri payment/refund", ErrInvalidTransaction)
	case t.Amount <= 0:
		return fmt.Errorf("%w: amount harus > 0", ErrInvalidTransaction)
	case t.BalanceAfter < 0:
		return fmt.Errorf("%w: balance_after negatif", ErrInvalidTransaction)
	}
	return nil
}

func isSet(id *uuid.UUID) bool { return id != nil && *id != uuid.Nil }

// TransactionRepository hanya tersedia lewat Repos di dalam TxManager.WithinTx: entri ledger
// selalu ditulis dalam transaksi yang sama dengan perubahan saldonya.
type TransactionRepository interface {
	// Insert menyimpan entri baru; ditolak jika t.Validate() gagal.
	Insert(ctx context.Context, t Transaction) error
	// FindByReference mencari entri wallet bertipe typ dengan reference_id ref (backstop
	// Idempotency-Key: operasi yang sudah ter-COMMIT). ErrNotFound jika tidak ada. Dipanggil
	// SETELAH wallet dikunci, sehingga commit tx lain dengan reference sama sudah terlihat.
	FindByReference(ctx context.Context, walletID uuid.UUID, typ TransactionType, ref uuid.UUID) (Transaction, error)
	// FindByPaymentRequest: entri bertipe typ milik invoice (maks. satu — UNIQUE parsial
	// (payment_request_id, type)). Rekonstruksi hasil checkout yang sudah ter-COMMIT; dipanggil
	// setelah invoice dikunci. ErrNotFound jika tidak ada.
	FindByPaymentRequest(ctx context.Context, paymentRequestID uuid.UUID, typ TransactionType) (Transaction, error)
}

// Cursor: posisi keyset (created_at, id) — baris terakhir halaman sebelumnya. Halaman berikutnya
// berisi baris yang (CreatedAt, ID)-nya lebih kecil (urutan terbaru dulu). Dipakai riwayat wallet
// dan daftar invoice merchant (format opaque: usecase/keyset).
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// TransactionCursor: nama lama Cursor untuk riwayat wallet.
type TransactionCursor = Cursor

// TransactionFilter: kriteria riwayat yang SUDAH divalidasi usecase.
type TransactionFilter struct {
	Types []TransactionType  // kosong = semua tipe
	From  *time.Time         // inklusif
	To    *time.Time         // eksklusif
	After *TransactionCursor // nil = halaman pertama
	Limit int                // jumlah baris maksimal yang diambil (> 0)
}

// WalletTransaction: entri ledger wallet + lawan transaksinya. CounterpartyWalletID hanya terisi
// untuk transfer_in/transfer_out (wallet di sisi lain reference_id yang sama).
type WalletTransaction struct {
	Transaction
	CounterpartyWalletID *uuid.UUID
}

// TransactionReader: baca riwayat di luar transaksi (tanpa lock).
type TransactionReader interface {
	// ListByWallet mengembalikan entri wallet terurut CreatedAt DESC, ID DESC, maksimal f.Limit.
	ListByWallet(ctx context.Context, walletID uuid.UUID, f TransactionFilter) ([]WalletTransaction, error)
}
